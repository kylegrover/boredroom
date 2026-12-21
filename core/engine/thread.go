package engine

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/core/session"
	"github.com/kylegrover/boredroom/plugins/elo"
	"github.com/kylegrover/boredroom/plugins/interest"
)

// Offer contains no stable answer identifiers. Previewing it creates no attempt.
type Offer struct {
	Key    string `json:"offer"`
	Prompt string `json:"prompt"`
	Reason string `json:"reason"`
}

type Thread struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	Prompt      string `json:"prompt"`
	Answer      string `json:"answer"`
	Correct     *bool  `json:"correct,omitempty"`
	Explanation string `json:"explanation"`
	Detour      string `json:"detour"`
	Reading     string `json:"reading,omitempty"`
	Practice    bool   `json:"practice"`
}

func (t Thread) Right() bool { return t.Correct != nil && *t.Correct }

var ErrThreadChanged = errors.New("this question or reading has changed; reload to continue")

func (e *Engine) ThreadOffer() (*Offer, error) {
	tx, err := e.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q, _, err := e.offer(tx)
	return q, err
}

// A thread is an optional route into an existing typed card. Don't displace
// an open attempt, repeat today's feedback, or bypass a muted subject.
func (e *Engine) offer(x ledger.Execer) (*Offer, *presentation, error) {
	now := e.Now()
	day := session.DayStart(x, now).UnixMilli()
	rows, err := x.Query(`SELECT c.id,m.due,coalesce((SELECT max(id) FROM event WHERE card_id=c.id),'')
 FROM card c JOIN note n ON n.id=c.note_id LEFT JOIN d_card_memory m ON m.card_id=c.id
 WHERE c.status='active' AND n.status='active' AND c.exercise='typed' AND c.schedule='srs'
 AND json_extract(n.fields,'$.reading')<>'' AND json_extract(n.fields,'$.detour')<>''
 AND (m.due IS NULL OR m.due<=?) AND NOT EXISTS(SELECT 1 FROM d_session WHERE current_card=c.id)
 AND NOT EXISTS(SELECT 1 FROM event WHERE card_id=c.id AND ts>=min(?,?) AND verb IN ('answered','revealed','skipped','asserted'))
 ORDER BY m.due IS NULL,m.due,n.rowid,c.id`, now.UnixMilli(), day, now.Add(-2*time.Hour).UnixMilli())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	type candidate struct {
		id, last string
		due      sql.NullInt64
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.due, &c.last); err != nil {
			return nil, nil, err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	for _, c := range candidates {
		l, err := exercise.Load(x, e.Cat, c.id)
		if err != nil {
			return nil, nil, err
		}
		if l.T.PracticeOnly || interest.Flagged(x, c.id) || interest.CardWeight(x, l.Card) <= 0 || l.T.GradingFor("typed") == "none" || l.T.Hint != "" {
			continue
		}
		prepared, err := exercise.Prepare(x, e.Cat, l, "typed", nil)
		if err != nil {
			continue
		}
		v, err := exercise.Render(x, e.Cat, l, prepared)
		if err != nil {
			return nil, nil, err
		}
		if v.Prompt.Text == "" || v.Prompt.Image != "" {
			continue
		}
		pool, reason := "new", "A new question with a short story behind it. Checking an answer adds it to review."
		if c.due.Valid {
			pool, reason = "due", "You’ve seen this one before. It’s due for a check."
		} else {
			limits, err := session.ComputeLimits(x, now)
			if err != nil {
				return nil, nil, err
			}
			if limits.AllowedNew == 0 {
				pool, reason = "detour", "Your review queue is full. Try this for fun, without adding a review."
			}
		}
		rev, err := fingerprint(l)
		if err != nil {
			return nil, nil, err
		}
		vh, err := fingerprint(v)
		if err != nil {
			return nil, nil, err
		}
		key, err := fingerprint([]string{rev, vh, c.last, pool})
		if err != nil {
			return nil, nil, err
		}
		return &Offer{key, v.Prompt.Text, reason}, &presentation{loaded: l, view: v, data: presentedData{Presented: *prepared, Pool: pool, Revision: rev, ViewHash: vh, Assessment: model.AssessmentFor(l.Card)}}, nil
	}
	return nil, nil, nil
}

// AnswerOffer rechecks the offer, records the presentation and resolves it
// atomically. No artificial round or backdated response time is needed.
func (e *Engine) AnswerOffer(actor, key, answer string, reveal bool) (*Thread, error) {
	answer = strings.TrimSpace(answer)
	if !reveal && answer == "" {
		return nil, errors.New("enter an answer or choose to reveal it")
	}
	var result Thread
	err := e.Runner.Write(func(tx *model.Tx) error {
		q, p, err := e.offer(tx)
		if err != nil {
			return err
		}
		if q == nil || q.Key != key {
			return ErrThreadChanged
		}
		l := p.loaded
		p.data.Predicted = elo.Predict(tx, l.Card, 0)
		p.event = &ledger.Event{Actor: actor, Verb: ledger.Presented, V: 2, CardID: l.Card.ID, NoteID: l.Note.ID, TS: e.Now().UnixMilli()}
		p.event.SetData(p.data)
		if err := tx.Emit(p.event); err != nil {
			return err
		}
		a := Action{Kind: "answer", Response: exercise.Response{Value: answer}}
		if reveal {
			a = Action{Kind: "reveal"}
		}
		out := &Outcome{}
		if err := e.resolve(tx, actor, p, a, judgeResult{}, out); err != nil {
			return err
		}
		result = Thread{ID: ledger.NewID(), State: "feedback", Prompt: q.Prompt, Answer: out.Result.Expected, Explanation: catalog.ExpandText(l.T.Extra, l.Note.Fields), Correct: out.Result.Correct, Detour: catalog.FieldString(l.Note.Fields["detour"]), Reading: catalog.FieldString(l.Note.Fields["reading"]), Practice: p.data.Pool == "detour"}
		if reveal {
			result.Correct = nil
		}
		start := &ledger.Event{ID: result.ID, Actor: actor, Verb: ledger.ThreadStarted, RefID: p.event.ID, TS: e.Now().UnixMilli()}
		start.SetData(result)
		result.Reading = ""
		return tx.Emit(start)
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// Snapshot the reading with the feedback. A saved detour survives an edit or
// removal of its source. Later steps change only the reading, never credit.
func threadAt(x ledger.Execer, id string) (*Thread, error) {
	ev, err := ledger.Get(x, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrThreadChanged
	}
	if err != nil {
		return nil, err
	}
	if ev.Verb != ledger.ThreadStarted {
		return nil, ErrThreadChanged
	}
	var t Thread
	if err := ev.DataInto(&t); err != nil {
		return nil, err
	}
	err = x.QueryRow(`SELECT json_extract(data,'$.state') FROM event WHERE verb=? AND ref_id=? ORDER BY id DESC LIMIT 1`, ledger.ThreadStep, id).Scan(&t.State)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return &t, nil
}
func (e *Engine) Thread(id string) (*Thread, error) {
	t, err := threadAt(e.DB, id)
	if err == nil && t.State != "reading" {
		t.Reading = ""
	}
	return t, err
}

func (e *Engine) StepThread(actor, id, action string) (*Thread, error) {
	var t *Thread
	err := e.Runner.Write(func(tx *model.Tx) error {
		var err error
		t, err = threadAt(tx, id)
		if err != nil {
			return err
		}
		switch {
		case action == "read" && (t.State == "feedback" || t.State == "saved"):
			t.State = "reading"
		case action == "save" && (t.State == "feedback" || t.State == "reading"):
			t.State = "saved"
		case action == "finish" && t.State == "reading":
			t.State = "finished"
		case action == "stop" && (t.State == "feedback" || t.State == "reading" || t.State == "saved"):
			t.State = "stopped"
		default:
			return ErrThreadChanged
		}
		ev := &ledger.Event{Actor: actor, Verb: ledger.ThreadStep, RefID: id, TS: e.Now().UnixMilli()}
		ev.SetData(map[string]string{"state": t.State})
		if t.State != "reading" {
			t.Reading = ""
		}
		return tx.Emit(ev)
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (e *Engine) PendingThreads() ([]Thread, error) {
	rows, err := e.DB.Query(`SELECT id,json_extract(data,'$.detour'),(SELECT json_extract(s.data,'$.state') FROM event s WHERE s.verb=? AND s.ref_id=event.id ORDER BY id DESC LIMIT 1) AS step FROM event WHERE verb=? AND step IN ('saved','reading') ORDER BY id DESC`, ledger.ThreadStep, ledger.ThreadStarted)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Thread
	for rows.Next() {
		var t Thread
		if err := rows.Scan(&t.ID, &t.Detour, &t.State); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}
