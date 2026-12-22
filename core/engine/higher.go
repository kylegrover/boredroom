package engine

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// Higher or lower: is the next one's number above or below this one's? The
// setting names a template whose answer is a plain number.
const (
	HigherStarted = "x.higher.started"
	HigherTurn    = "x.higher.turn"
	higherMisses  = 3
	higherItems   = 31
	higherClosest = 1.15 // never ask about numbers nearer than this ratio
)

var ErrNoHigher = errors.New("no higher or lower game available")

// Higher pins every item in play order, so later data can't regrade a run.
// Never send the items after the current one to the client.
type Higher struct {
	ID       string         `json:"-"`
	Rules    string         `json:"rules"`
	Measure  string         `json:"measure"`
	Source   string         `json:"source"`
	Items    []HigherItem   `json:"items"`
	Progress HigherProgress `json:"-"`
}

type HigherItem struct {
	Note  string  `json:"note"`
	Name  string  `json:"name"`
	Image string  `json:"image,omitempty"`
	Value float64 `json:"value"`
}

// Each turn stores the guess and the resulting state.
type HigherProgress struct {
	Turn   string `json:"-"`
	Guess  string `json:"guess,omitempty"` // higher | lower
	Hit    bool   `json:"hit"`
	At     int    `json:"at"` // index of the item whose number is showing
	Right  int    `json:"right"`
	Misses []int  `json:"misses,omitempty"` // indexes guessed wrong
	Streak int    `json:"streak"`
	End    string `json:"end,omitempty"`
}

func (h *Higher) Known() HigherItem { return h.Items[h.Progress.At] }
func (h *Higher) Next() HigherItem  { return h.Items[h.Progress.At+1] }
func (h *Higher) Remaining() int    { return higherMisses - len(h.Progress.Misses) }

// Seen lists the items already revealed, in order.
func (h *Higher) Seen() []HigherItem { return h.Items[:h.Progress.At+1] }
func (h *Higher) Missed(i int) bool {
	for _, m := range h.Progress.Misses {
		if m == i {
			return true
		}
	}
	return false
}

// higherPool reads every note with a usable number for the set template.
func (e *Engine) higherPool(x ledger.Execer) (*Higher, error) {
	kind, name, ok := strings.Cut(config.String(x, "games.higher_lower"), "#")
	if !ok {
		return nil, ErrNoHigher
	}
	k, err := e.Cat.Kind(x, kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoHigher
	}
	if err != nil {
		return nil, err
	}
	t, ok := k.Templates[name]
	if !ok {
		return nil, ErrNoHigher
	}
	image, _ := catalog.SoleField(t.Prompt)
	if k.Fields[image].Type != "image" {
		image = ""
	}
	notes, err := e.Cat.NotesOfKind(x, kind)
	if err != nil {
		return nil, err
	}
	h := &Higher{Rules: "higher/v1", Measure: t.Title}
	for _, n := range notes {
		v, err := strconv.ParseFloat(strings.TrimSpace(catalog.Expand(t.Answer, n.Fields)), 64)
		title := catalog.First(catalog.FieldString(n.Fields[k.PrimaryField()]))
		if err != nil || !(v > 0) || title == "" {
			continue
		}
		it := HigherItem{Note: n.ID, Name: title, Value: v}
		if image != "" {
			it.Image = exercise.AssetURL(n, catalog.FieldString(n.Fields[image]))
		}
		if h.Source == "" {
			h.Source = catalog.ExpandText(t.Extra, n.Fields)
		}
		h.Items = append(h.Items, it)
	}
	if len(h.Items) < 4 {
		return nil, ErrNoHigher
	}
	return h, nil
}

// higherOrder lays out a run from shuffled items. Early pairs are far apart
// and later ones closer, but never so close that the estimates decide it.
func higherOrder(pool []HigherItem) []HigherItem {
	out := []HigherItem{pool[0]}
	pool = append([]HigherItem(nil), pool[1:]...)
	for len(out) < higherItems {
		least := 3.0
		if len(out) > 5 {
			least = 1.5
		}
		if len(out) > 15 {
			least = higherClosest
		}
		last, pick := out[len(out)-1].Value, -1
		for _, gap := range []float64{least, higherClosest} {
			for i, it := range pool {
				if max(it.Value, last)/min(it.Value, last) >= gap {
					pick = i
					break
				}
			}
			if pick >= 0 {
				break
			}
		}
		if pick < 0 {
			break
		}
		out = append(out, pool[pick])
		pool = append(pool[:pick], pool[pick+1:]...)
	}
	return out
}

// HigherReady describes the game on offer (without items), the latest run if
// it's unfinished, and the most right in one run. Nil means nothing to play.
// It never writes.
func (e *Engine) HigherReady() (offer, open *Higher, best int, err error) {
	offer, err = e.higherPool(e.DB)
	if errors.Is(err, ErrNoHigher) {
		return nil, nil, 0, nil
	}
	if err != nil {
		return nil, nil, 0, err
	}
	offer.Items = nil
	err = e.DB.QueryRow(`SELECT coalesce(max(json_extract(t.data,'$.right')),0) FROM event t JOIN event s ON s.id=t.session_id
 WHERE t.verb=? AND json_extract(s.data,'$.measure')=?`, HigherTurn, offer.Measure).Scan(&best)
	if err != nil {
		return nil, nil, 0, err
	}
	last, err := ledger.List(e.DB, ledger.Filter{Verb: HigherStarted, Desc: true, Limit: 1})
	if err != nil || len(last) == 0 {
		return offer, nil, best, err
	}
	h, err := e.Higher(last[0].ID)
	if err != nil || h.Progress.End != "" {
		return offer, nil, best, err
	}
	return offer, h, best, nil
}

func (e *Engine) StartHigher() (string, error) {
	id := ledger.NewID()
	err := e.Runner.Write(func(tx *model.Tx) error {
		h, err := e.higherPool(tx)
		if err != nil {
			return err
		}
		e.Rand.Shuffle(len(h.Items), func(i, j int) { h.Items[i], h.Items[j] = h.Items[j], h.Items[i] })
		h.Items = higherOrder(h.Items)
		if len(h.Items) < 2 {
			return ErrNoHigher
		}
		ev := &ledger.Event{ID: id, Actor: "me", Verb: HigherStarted, SessionID: id, TS: e.Now().UnixMilli()}
		ev.SetData(h)
		return tx.Emit(ev)
	})
	return id, err
}

func loadHigher(x ledger.Execer, id string) (*Higher, error) {
	ev, err := ledger.Get(x, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoHigher
	}
	if err != nil {
		return nil, err
	}
	if ev.Verb != HigherStarted {
		return nil, ErrNoHigher
	}
	var h Higher
	if err := ev.DataInto(&h); err != nil {
		return nil, err
	}
	if h.Rules != "higher/v1" || len(h.Items) < 2 {
		return nil, errors.New("unknown higher or lower rules")
	}
	h.ID, h.Progress.Turn = id, id
	turns, err := ledger.List(x, ledger.Filter{SessionID: id, Verb: HigherTurn, Desc: true, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(turns) > 0 {
		if err := turns[0].DataInto(&h.Progress); err != nil {
			return nil, err
		}
		h.Progress.Turn = turns[0].ID
	}
	return &h, nil
}

func (e *Engine) Higher(id string) (*Higher, error) { return loadHigher(e.DB, id) }

// PlayHigher is the only write path for a run.
func (e *Engine) PlayHigher(id, turn, guess string) error {
	if guess != "higher" && guess != "lower" {
		return ErrGameAction
	}
	return e.Runner.Write(func(tx *model.Tx) error {
		h, err := loadHigher(tx, id)
		if err != nil {
			return err
		}
		p := &h.Progress
		if p.Turn != turn || p.End != "" {
			return ErrGameTurn
		}
		p.Guess = guess
		p.Hit = (h.Next().Value > h.Known().Value) == (guess == "higher")
		p.At++
		if p.Hit {
			p.Right++
			p.Streak++
		} else {
			p.Misses = append(p.Misses, p.At)
			p.Streak = 0
		}
		switch {
		case h.Remaining() <= 0:
			p.End = "Three misses"
		case p.At == len(h.Items)-1:
			p.End = "You reached the end"
		}
		ev := &ledger.Event{Actor: "me", Verb: HigherTurn, SessionID: id, RefID: turn, TS: e.Now().UnixMilli()}
		ev.SetData(p)
		return tx.Emit(ev)
	})
}
