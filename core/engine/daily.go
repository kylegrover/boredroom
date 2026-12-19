package engine

import (
	"database/sql"
	"errors"
	"strings"
	"unicode"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/plugins/interest"
)

var ErrRepeatedGuess = errors.New("already guessed")
var ErrNoOutline = errors.New("no outline puzzle available")

// Outline freezes the picture, answer contract and clues at explicit start.
// Never send this record to the client: even the asset path may be a clue.
type Outline struct {
	card, note string          // stored on the start event, not in its payload
	ID         string          `json:"-"`
	Day        string          `json:"day"`
	Bonus      bool            `json:"bonus"`
	Rules      string          `json:"rules"`
	Pack       string          `json:"pack"`
	Revision   string          `json:"revision"`
	File       string          `json:"file"`
	Answers    []string        `json:"answers"`
	Clues      []string        `json:"clues"`
	Extra      string          `json:"extra"`
	Target     *OutlinePoint   `json:"target,omitempty"`
	Progress   OutlineProgress `json:"-"`
}

// Each turn stores the resulting cursor, so resume never regrades guesses.
type OutlineProgress struct {
	Turn    string       `json:"-"`
	Guesses []string     `json:"guesses"`
	Fixes   []OutlineFix `json:"fixes,omitempty"`
	Hints   int          `json:"hints"`
	End     string       `json:"end,omitempty"`
}

func (p *Outline) VisibleClues() []string { return p.Clues[:p.Progress.Hints] }
func (p *Outline) Remaining() int         { return 6 - len(p.Progress.Guesses) }

func outlineIDs(x ledger.Execer, query string, args ...any) ([]string, error) {
	rows, err := x.Query(query, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// Unplayed cards first, then the least recently drawn. Only use local,
// revision-pinned images. A missing or incompatible pack hides the launcher.
func (e *Engine) drawOutline(x ledger.Execer, preview bool) (*Outline, error) {
	kind, template, ok := strings.Cut(config.String(x, "games.daily_outline"), "#")
	if !ok {
		return nil, ErrNoOutline
	}
	k, err := e.Cat.Kind(x, kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoOutline
	}
	if err != nil {
		return nil, err
	}
	t := k.Templates[template]
	field, ok := catalog.SoleField(t.Prompt)
	if !ok || k.Fields[field].Type != "image" || !t.Allows("typed") {
		return nil, ErrNoOutline
	}
	intr, err := interest.Load(x)
	if err != nil {
		return nil, err
	}
	query := `SELECT c.id FROM card c JOIN note n ON n.id=c.note_id
	 WHERE n.kind_id=? AND c.template=? AND c.status='active' AND n.status='active' AND n.pack_revision<>''`
	if !preview {
		query += ` ORDER BY (SELECT max(rowid) FROM event WHERE verb='daily.started' AND card_id=c.id), random()`
	}
	ids, err := outlineIDs(x, query, kind, template)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if intr.Flagged(id) {
			continue
		}
		l, err := exercise.Load(x, e.Cat, id)
		if err != nil {
			return nil, err
		}
		if intr.CardWeight(l.Card.Concepts) <= 0 {
			continue
		}
		n := l.Note
		file, local := catalog.PackImagePath(catalog.FieldString(n.Fields[field]))
		pack, installed := strings.CutPrefix(n.SourceID, "pack:")
		answers := catalog.Alternatives(catalog.Expand(t.Answer, n.Fields))
		if !installed || !local || len(answers) == 0 {
			continue
		}
		p := &Outline{Rules: "outline/v1", Pack: pack, Revision: n.PackRevision, File: file, Answers: answers, Extra: catalog.Expand(t.Extra, n.Fields)}
		if t.Options != nil && t.Options.Near != "" {
			if area := catalog.FieldString(n.Fields[t.Options.Near]); area != "" {
				p.Clues = append(p.Clues, "Region: "+area)
			}
		}
		mask := []rune(answers[0])
		for i, r := range mask {
			if i > 0 && unicode.IsLetter(r) {
				mask[i] = '•'
			}
		}
		p.Clues = append(p.Clues, string(mask))
		p.card, p.note = id, n.ID
		return p, nil
	}
	return nil, ErrNoOutline
}

func dailyID(x ledger.Execer, day, after string) (string, error) {
	var id string
	var err error
	if after != "" {
		err = x.QueryRow(`SELECT id FROM event WHERE verb=? AND ref_id=?`, ledger.DailyStarted, after).Scan(&id)
	} else {
		err = x.QueryRow(`SELECT id FROM event WHERE verb=? AND ref_id IS NULL AND json_extract(data,'$.day')=?`, ledger.DailyStarted, day).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// TodayOutline is read-only. An empty ID means available but not started.
func (e *Engine) TodayOutline() (*Outline, error) {
	day := e.Now().In(config.Location(e.DB)).Format("2006-01-02")
	id, err := dailyID(e.DB, day, "")
	if err != nil {
		return nil, err
	}
	if id != "" {
		return e.Outline(id)
	}
	_, err = e.drawOutline(e.DB, true)
	if errors.Is(err, ErrNoOutline) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Outline{Day: day}, nil
}

// A bonus is linked to a completed puzzle, never a replacement for today.
// Serialize the lookup and append so duplicate starts resolve to one run.
func (e *Engine) StartOutline(after string) (string, error) {
	var id string
	err := e.Runner.Write(func(tx *model.Tx) error {
		now := e.Now()
		day := now.In(config.Location(tx)).Format("2006-01-02")
		var err error
		id, err = dailyID(tx, day, after)
		if err != nil || id != "" {
			return err
		}
		if after != "" {
			prev, _, err := loadOutline(tx, after)
			if err != nil {
				return err
			}
			if prev.Progress.End == "" {
				return ErrGameAction
			}
		}
		p, err := e.drawOutline(tx, false)
		if err != nil {
			return err
		}
		if err := p.enableCompass(tx); err != nil {
			return err
		}
		p.Day, p.Bonus = day, after != ""
		id = ledger.NewID()
		ev := &ledger.Event{ID: id, Actor: "me", Verb: ledger.DailyStarted, SessionID: id, RefID: after, CardID: p.card, NoteID: p.note, TS: now.UnixMilli()}
		ev.SetData(p)
		if err := tx.Emit(ev); err != nil {
			return err
		}
		return showOutline(tx, ev, ev, "outline")
	})
	return id, err
}

func showOutline(tx *model.Tx, start, turn *ledger.Event, display string) error {
	ev := &ledger.Event{Actor: "me", Verb: ledger.GameShown, SessionID: start.ID, RefID: turn.ID, CardID: start.CardID, NoteID: start.NoteID, TS: turn.TS}
	ev.SetData(map[string]string{"mode": "outline", "display": display})
	return tx.Emit(ev)
}

func loadOutline(x ledger.Execer, id string) (*Outline, *ledger.Event, error) {
	ev, err := ledger.Get(x, id)
	if err != nil {
		return nil, nil, err
	}
	if ev.Verb != ledger.DailyStarted {
		return nil, nil, ErrNoOutline
	}
	var p Outline
	if err := ev.DataInto(&p); err != nil {
		return nil, nil, err
	}
	if !(p.Rules == "outline/v1" && p.Target == nil || p.Rules == "outline/v2" && p.Target != nil) {
		return nil, nil, errors.New("unknown outline rules")
	}
	p.ID, p.Progress.Turn = id, id
	turns, err := ledger.List(x, ledger.Filter{SessionID: id, Verb: ledger.DailyTurn, Desc: true, Limit: 1})
	if err != nil {
		return nil, nil, err
	}
	if len(turns) > 0 {
		if err := turns[0].DataInto(&p.Progress); err != nil {
			return nil, nil, err
		}
		p.Progress.Turn = turns[0].ID
	}
	return &p, ev, nil
}

func (e *Engine) Outline(id string) (*Outline, error) {
	p, _, err := loadOutline(e.DB, id)
	return p, err
}

// RecentOutlines lists actual daily starts, not bonus runs or missed days.
func (e *Engine) RecentOutlines() ([]*Outline, error) {
	ids, err := outlineIDs(e.DB, `SELECT id FROM event WHERE verb=? AND ref_id IS NULL ORDER BY rowid DESC LIMIT 7`, ledger.DailyStarted)
	if err != nil {
		return nil, err
	}
	var out []*Outline
	for _, id := range ids {
		p, err := e.Outline(id)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (e *Engine) PlayOutline(id, turn, action, guess string) error {
	return e.Runner.Write(func(tx *model.Tx) error {
		p, start, err := loadOutline(tx, id)
		if err != nil {
			return err
		}
		s := &p.Progress
		if s.Turn != turn || s.End != "" {
			return ErrGameTurn
		}
		switch action {
		case "guess":
			guess = strings.TrimSpace(guess)
			if len(guess) > 256 || !gameMatch(guess, []string{guess}) {
				return ErrGameAction
			}
			var solved bool
			if p.Target != nil {
				solved, err = p.compassGuess(tx, guess)
				if err != nil {
					return err
				}
			} else {
				if gameMatch(guess, s.Guesses) {
					return ErrRepeatedGuess
				}
				solved = gameMatch(guess, p.Answers)
			}
			s.Guesses = append(s.Guesses, guess)
			if solved {
				s.End = "Solved"
			} else if p.Remaining() == 0 {
				s.End = "Out of guesses"
			}
		case "hint":
			if s.Hints >= len(p.Clues) {
				return ErrGameAction
			}
			s.Hints++
		case "reveal":
			s.End = "Revealed"
		default:
			return ErrGameAction
		}
		ev := &ledger.Event{Actor: "me", Verb: ledger.DailyTurn, SessionID: id, RefID: turn, TS: e.Now().UnixMilli(), CardID: start.CardID, NoteID: start.NoteID}
		ev.SetData(s)
		if err := tx.Emit(ev); err != nil {
			return err
		}
		if s.End != "" {
			return showOutline(tx, start, ev, "results")
		}
		if action == "hint" {
			return showOutline(tx, start, ev, "hint")
		}
		return nil
	})
}
