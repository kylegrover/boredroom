package engine

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/exercise"
)

// PackDiff compares what two folders of the same pack would put in play.
// Learning history attaches to card IDs, so the diff is about cards: which
// appear, which disappear (and would be retired), and which keep their ID
// but now ask or accept something different.
type PackDiff struct {
	Pack      string       `json:"pack"`
	From      string       `json:"from"`
	To        string       `json:"to"`
	Added     []string     `json:"added,omitempty"`
	Retired   []string     `json:"retired,omitempty"`
	Changed   []CardChange `json:"changed,omitempty"`
	Unchanged int          `json:"unchanged"`
}

// CardChange is a card that keeps its ID across the two folders. Answer
// changes matter most: the same history now stands for a different answer.
type CardChange struct {
	Card   string   `json:"card"`
	Fields []string `json:"fields"` // prompt | answer | exercise | schedule | concepts | extra
	Before string   `json:"before,omitempty"`
	After  string   `json:"after,omitempty"`
}

type cardFace struct {
	Prompt, Answer, Exercise, Schedule, Concepts, Extra string
}

// DiffPacks loads each folder into its own in-memory instance and compares
// their active cards. Neither touches a data folder.
func DiffPacks(from, to string) (*PackDiff, error) {
	a, ida, va, err := packFaces(from)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", from, err)
	}
	b, idb, vb, err := packFaces(to)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", to, err)
	}
	if ida != idb {
		return nil, fmt.Errorf("different packs: %s and %s", ida, idb)
	}
	d := &PackDiff{Pack: ida, From: va, To: vb}
	for id, fb := range b {
		fa, ok := a[id]
		if !ok {
			d.Added = append(d.Added, id)
			continue
		}
		var fields []string
		for _, c := range []struct {
			name   string
			before string
			after  string
		}{{"prompt", fa.Prompt, fb.Prompt}, {"answer", fa.Answer, fb.Answer}, {"exercise", fa.Exercise, fb.Exercise},
			{"schedule", fa.Schedule, fb.Schedule}, {"concepts", fa.Concepts, fb.Concepts}, {"extra", fa.Extra, fb.Extra}} {
			if c.before != c.after {
				fields = append(fields, c.name)
			}
		}
		if len(fields) == 0 {
			d.Unchanged++
			continue
		}
		ch := CardChange{Card: id, Fields: fields}
		if fa.Answer != fb.Answer {
			ch.Before, ch.After = fa.Answer, fb.Answer
		} else if fa.Prompt != fb.Prompt {
			ch.Before, ch.After = fa.Prompt, fb.Prompt
		}
		d.Changed = append(d.Changed, ch)
	}
	for id := range a {
		if _, ok := b[id]; !ok {
			d.Retired = append(d.Retired, id)
		}
	}
	slices.Sort(d.Added)
	slices.Sort(d.Retired)
	slices.SortFunc(d.Changed, func(x, y CardChange) int { return cmp.Compare(x.Card, y.Card) })
	return d, nil
}

// packFaces installs one folder and reads what each active card asks and
// accepts, independent of random option order.
func packFaces(dir string) (map[string]cardFace, string, string, error) {
	e, err := Open("")
	if err != nil {
		return nil, "", "", err
	}
	defer e.Close()
	clock := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { clock = clock.Add(time.Second); return clock }
	p, _, err := e.InstallPack(dir, "me")
	if err != nil {
		return nil, "", "", err
	}
	rows, err := e.DB.Query(`SELECT c.id FROM card c JOIN note n ON n.id=c.note_id
		WHERE n.source_id=? AND c.status='active'`, "pack:"+p.Manifest.ID)
	if err != nil {
		return nil, "", "", err
	}
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	out := map[string]cardFace{}
	for _, id := range ids {
		l, err := exercise.Load(e.DB, e.Cat, id)
		if err != nil {
			return nil, "", "", err
		}
		v, err := exercise.Render(e.DB, e.Cat, l, &exercise.Presented{Exercise: l.T.Exercise, Mode: modeOf(l)})
		if err != nil {
			return nil, "", "", fmt.Errorf("%s: %w", id, err)
		}
		concepts, _ := json.Marshal(l.Card.Concepts)
		prompt := v.Title + " | " + v.Prompt.Text + v.Prompt.Image + v.ClozeBefore + "___" + v.ClozeAfter
		out[id] = cardFace{
			Prompt:   prompt,
			Answer:   answerOf(l),
			Exercise: l.Card.Exercise,
			Schedule: l.Card.Schedule,
			Concepts: string(concepts),
			Extra:    v.Extra,
		}
	}
	return out, p.Manifest.ID, p.Manifest.Version, nil
}

func modeOf(l *exercise.Loaded) string {
	if l.T.Map != nil {
		return l.T.Map.Mode
	}
	return ""
}

// answerOf is what counts as right, in the card's own terms: the expanded
// answer for typed cards, the cloze gap, the item order, or the note itself
// for choices (the note's identity is the answer).
func answerOf(l *exercise.Loaded) string {
	switch l.T.Exercise {
	case "typed", "reveal", "fact":
		return catalog.Expand(l.T.Answer, l.Note.Fields)
	case "cloze":
		return catalog.Expand(l.T.Text, l.Note.Fields)
	case "order":
		b, _ := json.Marshal(l.Note.Fields[l.T.Items])
		return string(b)
	}
	return l.Note.ID
}
