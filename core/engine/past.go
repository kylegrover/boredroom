package engine

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
)

// PastAnswer is one recorded answer, as it was asked and graded at the time.
type PastAnswer struct {
	ID       string
	TS       int64
	Prompt   string
	Image    string
	Expected string
	Given    string
	Correct  bool
	Kind     string // evidence kind: independent, practice, self_report
	Undone   bool
}

// PastAnswers lists graded answers, newest first, starting before the given
// event ID (empty for the latest). Undone answers stay listed and marked.
// more reports whether older ones remain. It reads only.
func (e *Engine) PastAnswers(before string, limit int) (out []PastAnswer, more bool, err error) {
	rows, err := e.DB.Query(`SELECT a.id, a.ts, coalesce(a.card_id,''), a.correct, coalesce(a.data,'{}'), coalesce(p.data,'{}'),
		coalesce((SELECT json_extract(t.data,'$.prompt') FROM event t WHERE t.verb=? AND t.ref_id=a.ref_id LIMIT 1),''),
		EXISTS(SELECT 1 FROM event v WHERE v.verb=? AND v.ref_id=a.id)
		FROM event a LEFT JOIN event p ON p.id=a.ref_id AND p.verb=?
		WHERE a.verb=? AND a.correct IS NOT NULL AND (?='' OR a.id<?)
		ORDER BY a.id DESC LIMIT ?`, ledger.ThreadStarted, ledger.Voided, ledger.Presented, ledger.Answered, before, before, limit+1)
	if err != nil {
		return nil, false, err
	}
	type source struct {
		card string
		p    presentedData
	}
	var from []source
	for rows.Next() {
		var a PastAnswer
		var s source
		var data, shown string
		if err := rows.Scan(&a.ID, &a.TS, &s.card, &a.Correct, &data, &shown, &a.Prompt, &a.Undone); err != nil {
			rows.Close()
			return nil, false, err
		}
		var d struct {
			Expected string `json:"expected"`
			Given    string `json:"given"`
			Evidence struct {
				Kind string `json:"kind"`
			} `json:"evidence"`
		}
		if err := json.Unmarshal([]byte(data), &d); err != nil {
			rows.Close()
			return nil, false, err
		}
		// The home page question keeps its wording in the thread it opened.
		if json.Unmarshal([]byte(shown), &s.p) == nil && a.Prompt == "" {
			a.Prompt = s.p.Question.text()
		}
		a.Expected, a.Given, a.Kind = catalog.First(d.Expected), d.Given, d.Evidence.Kind
		out, from = append(out, a), append(from, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > limit {
		out, more = out[:limit], true
	}
	// Pictures and place names come from today's catalog, when it still has them.
	for i := range out {
		a := &out[i]
		a.Given, a.Expected = e.noteName(a.Given), e.noteName(a.Expected)
		if l, err := exercise.Load(e.DB, e.Cat, from[i].card); err == nil {
			a.Image = e.questionImage(l, &from[i].p.Presented)
		}
		if a.Prompt == "" {
			a.Prompt = from[i].card
		}
	}
	return out, more, nil
}

// UndoAnswer stops one answer from counting. The answer stays in the ledger;
// everything estimated from it is worked out again without it.
func (e *Engine) UndoAnswer(id string) error {
	ev, err := ledger.Get(e.DB, id)
	if err != nil || ev.Verb != ledger.Answered {
		return errors.New("no such answer")
	}
	return e.Void("me", id, "undone from history")
}

// text is the question in one line: the title, the prompt or both.
func (q *questionContext) text() string {
	if q == nil {
		return ""
	}
	p, t := strings.TrimSpace(q.Prompt), strings.TrimSpace(q.Title)
	if p == "" {
		return t
	}
	if t != "" && !strings.Contains(t, p) {
		return t + ": " + p
	}
	return p
}

// noteName turns a note ID, as a map answer records, into the note's name.
func (e *Engine) noteName(s string) string {
	if !strings.Contains(s, ":") || strings.Contains(s, " ") {
		return s
	}
	n, err := e.Cat.Note(e.DB, s)
	if err != nil || n == nil {
		return s
	}
	k, err := e.Cat.Kind(e.DB, n.KindID)
	if err != nil {
		return s
	}
	return catalog.First(catalog.FieldString(n.Fields[k.PrimaryField()]))
}

// questionImage is the question's picture. "Which is the flag of X?" shows
// picture options, not a prompt picture: use the right option.
func (e *Engine) questionImage(l *exercise.Loaded, p *exercise.Presented) string {
	if p != nil {
		if v, err := exercise.Render(e.DB, e.Cat, l, p); err == nil && v.Prompt.Image != "" {
			return v.Prompt.Image
		}
	}
	if o := l.T.Options; o != nil && l.Kind.Fields[o.From].Type == "image" {
		return exercise.AssetURL(l.Note, catalog.FieldString(l.Note.Fields[o.From]))
	}
	return ""
}

// RoundLesson is one item a round introduced, for the recap at the end.
type RoundLesson struct{ Prompt, Answer, Image string }

// RoundLessons lists what the round taught, in order, leaving out lessons
// that were skipped or already known. It reads only.
func (e *Engine) RoundLessons(sid string) ([]RoundLesson, error) {
	rows, err := e.DB.Query(`SELECT p.card_id, p.data FROM event p
		WHERE p.session_id=? AND p.verb=? AND json_extract(p.data,'$.pool')='learn'
		AND EXISTS(SELECT 1 FROM event a WHERE a.ref_id=p.id AND a.verb=?) ORDER BY p.id`, sid, ledger.Presented, ledger.Answered)
	if err != nil {
		return nil, err
	}
	type lesson struct{ card, data string }
	var found []lesson
	for rows.Next() {
		var l lesson
		if err := rows.Scan(&l.card, &l.data); err != nil {
			rows.Close()
			return nil, err
		}
		found = append(found, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []RoundLesson
	for _, f := range found {
		var d presentedData
		l, err := exercise.Load(e.DB, e.Cat, f.card)
		if err != nil || json.Unmarshal([]byte(f.data), &d) != nil {
			continue // the card has since left the catalog
		}
		out = append(out, RoundLesson{d.Question.text(), catalog.First(catalog.Expand(l.T.Answer, l.Note.Fields)), e.questionImage(l, &d.Presented)})
	}
	return out, nil
}
