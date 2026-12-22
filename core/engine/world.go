package engine

import (
	"math"
	"slices"
	"sort"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/plugins/fsrs"
)

// What the ledger can say about one place in one layer. Not tried is never
// the same as wrong, and practice is never the same as a check.
const (
	WorldNew    = "new"    // nothing recorded
	WorldMet    = "met"    // shown, copied or practised; no independent check yet
	WorldRight  = "right"  // the last independent check was right
	WorldDue    = "due"    // right last time, and due for another check
	WorldMissed = "missed" // the last independent check was wrong
)

// WorldStates lists the states in the order a legend shows them.
var WorldStates = []string{WorldRight, WorldDue, WorldMissed, WorldMet, WorldNew}

type WorldLayer struct {
	ID     string // the concept its cards belong to; a valid round topic
	Title  string
	Counts map[string]int // places per state
}

type WorldPlace struct {
	ID, Name, Shape string
	X, Y            float64           // middle of its box
	Small           bool              // hard to see at world scale
	States          map[string]string // by layer; absent when it has no card there
	Notes           []string          // its notes in the kinds that make up the layers
}

type World struct {
	Layers []WorldLayer // the map's own cards first
	Places []WorldPlace
}

func worse(a, b string) string {
	for _, s := range []string{WorldMissed, WorldDue, WorldRight, WorldMet} {
		if a == s || b == s {
			return s
		}
	}
	return WorldNew
}

// World draws your history on the first map kind installed. Another kind
// adds a layer when most of its notes are named after places on that map.
// It's nil without a map, and looking at it records nothing.
func (e *Engine) World() (*World, error) {
	src, err := e.boards()
	if err != nil || len(src) == 0 {
		return nil, err
	}
	base := src[0]
	box := base.t.Map.BBox
	if box == "" {
		box = "bbox"
	}
	w := &World{}
	at := map[string]int{} // by name
	for _, n := range base.notes {
		name := catalog.First(catalog.FieldString(n.Fields[base.t.Map.Label]))
		b, _ := n.Fields[box].([]any)
		if _, dup := at[name]; name == "" || dup || len(b) != 4 {
			continue
		}
		var v [4]float64
		for i := range b {
			v[i], _ = b[i].(float64)
		}
		at[name] = len(w.Places)
		w.Places = append(w.Places, WorldPlace{ID: n.ID, Name: name, Shape: catalog.FieldString(n.Fields[base.t.Map.Shape]),
			X: (v[0] + v[2]) / 2, Y: (v[1] + v[3]) / 2, Small: math.Max(v[2]-v[0], v[3]-v[1]) < 2.5, States: map[string]string{}})
	}
	seen, err := e.cardHistory()
	if err != nil {
		return nil, err
	}
	if err := e.boardHistory(src, base.kind, seen); err != nil {
		return nil, err
	}
	ids, err := outlineIDs(e.DB, `SELECT DISTINCT kind_id FROM note WHERE status='active' ORDER BY kind_id=? DESC, kind_id`, base.kind)
	if err != nil {
		return nil, err
	}
	now := e.Now().UnixMilli()
	layers := map[string]int{}
	for _, kind := range ids {
		k, err := e.Cat.Kind(e.DB, kind)
		if err != nil {
			return nil, err
		}
		notes, err := e.Cat.NotesOfKind(e.DB, kind)
		if err != nil {
			return nil, err
		}
		primary, place := k.PrimaryField(), map[string]int{}
		for _, n := range notes {
			if i, ok := at[catalog.First(catalog.FieldString(n.Fields[primary]))]; ok {
				place[n.ID] = i
			}
		}
		if len(place)*2 < len(notes) || len(place) < 2 {
			continue
		}
		for _, n := range notes {
			if i, ok := place[n.ID]; ok {
				w.Places[i].Notes = append(w.Places[i].Notes, n.ID)
			}
		}
		rows, err := e.DB.Query(`SELECT c.id,c.note_id,coalesce(m.due,0),coalesce(m.state,0),
 (SELECT concept_id FROM card_concept WHERE card_id=c.id ORDER BY weight DESC,concept_id LIMIT 1)
 FROM card c JOIN note n ON n.id=c.note_id LEFT JOIN d_card_memory m ON m.card_id=c.id
 WHERE n.kind_id=? AND n.status='active' AND c.status='active' AND c.schedule='srs'
 AND EXISTS(SELECT 1 FROM card_concept WHERE card_id=c.id) ORDER BY c.id`, kind)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, note, concept string
			var due, state int64
			if err := rows.Scan(&id, &note, &due, &state, &concept); err != nil {
				rows.Close()
				return nil, err
			}
			i, ok := place[note]
			if !ok {
				continue
			}
			s := seen[id]
			if s == "" {
				s = WorldNew
			}
			if s == WorldRight && due > 0 && due <= now && state != int64(fsrs.StateDone) {
				s = WorldDue
			}
			layer := catalog.Subject(concept)
			if _, ok := layers[layer]; !ok {
				layers[layer] = len(w.Layers)
				w.Layers = append(w.Layers, WorldLayer{ID: layer, Title: catalog.Humanize(layer), Counts: map[string]int{}})
			}
			if old, ok := w.Places[i].States[layer]; ok {
				s = worse(old, s)
			}
			w.Places[i].States[layer] = s
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for i := range w.Layers {
		l := &w.Layers[i]
		if c, err := e.Cat.Concept(e.DB, l.ID); err == nil {
			l.Title = c.Title
		}
		for _, p := range w.Places {
			if s, ok := p.States[l.ID]; ok {
				l.Counts[s]++
			}
		}
	}
	sort.Slice(w.Places, func(i, j int) bool { return w.Places[i].Name < w.Places[j].Name })
	return w, nil
}

// cardHistory reads each card's standing from the ledger: the latest
// independent check if there is one, else whether its answer has been seen.
func (e *Engine) cardHistory() (map[string]string, error) {
	rows, err := e.DB.Query(`SELECT card_id, verb='answered' AND coalesce(json_extract(data,'$.evidence.kind'),'')='independent', coalesce(correct,0)
 FROM event WHERE card_id IS NOT NULL AND (verb IN (?,?,?) OR verb=? AND json_extract(data,'$.display') IN ('copy','results','pair-board'))
 AND `+ledger.Live+` ORDER BY ts, id`, ledger.Answered, ledger.Revealed, ledger.GameTurn, ledger.GameShown)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id string
		var checked, correct bool
		if err := rows.Scan(&id, &checked, &correct); err != nil {
			return nil, err
		}
		switch {
		case checked && correct:
			out[id] = WorldRight
		case checked:
			out[id] = WorldMissed
		case out[id] == "":
			out[id] = WorldMet
		}
	}
	return out, rows.Err()
}

// boardHistory marks places found or shown in map games as met. Places the
// game never got to stay untried. In a version 1 event "missed" includes
// those too, so only version 2's list says anything about a place.
func (e *Engine) boardHistory(src []boardSrc, kind string, seen map[string]string) error {
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: BoardFinished, Live: true})
	if err != nil {
		return err
	}
	cards, err := outlineIDs(e.DB, `SELECT c.id FROM card c JOIN note n ON n.id=c.note_id WHERE n.kind_id=? AND c.status='active'`, kind)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		var d struct {
			Board  string   `json:"board"`
			Total  int      `json:"total"`
			Got    []string `json:"got"`
			Missed []string `json:"missed"`
			Hinted []string `json:"hinted"`
		}
		if ev.DataInto(&d) != nil {
			continue
		}
		i := slices.IndexFunc(src, func(b boardSrc) bool { return b.info.Slug == d.Board && b.kind == kind })
		if i < 0 {
			continue
		}
		b := src[i]
		if ev.V >= 2 {
			d.Got = append(append(d.Got, d.Missed...), d.Hinted...)
		} else if d.Got == nil {
			// Older games saved only what was left over. Work out the rest
			// from the places that existed then, unless some have gone since.
			old, err := outlineIDs(e.DB, `SELECT id FROM note WHERE kind_id=? AND created_at<=?`, kind, ev.TS)
			if err != nil {
				return err
			}
			regions := b.info.Regions
			if len(regions) == 0 {
				regions = []string{b.info.Title}
			}
			n := 0
			for _, note := range b.notes {
				if !slices.Contains(regions, catalog.FieldString(note.Fields[b.t.Map.Near])) || !slices.Contains(old, note.ID) {
					continue
				}
				n++
				if !slices.Contains(d.Missed, note.ID) {
					d.Got = append(d.Got, note.ID)
				}
			}
			if n != d.Total {
				continue
			}
		}
		for _, name := range e.locateTemplates(kind) {
			for _, note := range d.Got {
				if id := note + "#" + name; seen[id] == "" && slices.Contains(cards, id) {
					seen[id] = WorldMet
				}
			}
		}
	}
	return nil
}

func (e *Engine) locateTemplates(kind string) []string {
	k, err := e.Cat.Kind(e.DB, kind)
	if err != nil {
		return nil
	}
	var out []string
	for _, name := range k.TemplateNames() {
		if m := k.Templates[name].Map; m != nil && m.Mode == "locate" {
			out = append(out, name)
		}
	}
	return out
}
