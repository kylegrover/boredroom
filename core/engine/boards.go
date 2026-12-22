package engine

import (
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
)

// BoardFinished records one naming game. It is unscored: no card, grade or
// review, so it never moves tested accuracy, skill or the schedule.
const BoardFinished = "x.board.finished"

// BoardInfo is a region you can clear by naming every place in it.
type BoardInfo struct {
	Slug    string      `json:"slug"`
	Regions []string    `json:"regions,omitempty"`
	Title   string      `json:"title"`
	Concept string      `json:"concept"`
	Places  int         `json:"places"`
	Best    *BoardScore `json:"best,omitempty"`
	Plays   int         `json:"plays"`
	// EraseBest and ErasePlays are for Erase the map on the same region.
	EraseBest  *BoardScore `json:"erase_best,omitempty"`
	ErasePlays int         `json:"erase_plays"`
}

// Board modes: name every place by typing, or click the place asked for
// until the map is empty. Older events have no mode and are "name".
const (
	BoardName  = "name"
	BoardErase = "erase"
)

// BoardScore is the result of one game.
type BoardScore struct {
	Found   int   `json:"found"`
	Total   int   `json:"total"`
	Seconds int   `json:"seconds"`
	Wrong   int   `json:"wrong,omitempty"`
	At      int64 `json:"at"`
}

// BoardGame is a board ready to play.
type BoardGame struct {
	BoardInfo
	Map    *exercise.BoardMap    `json:"map"`
	Places []exercise.BoardPlace `json:"places"`
}

var ErrNoBoard = errors.New("no such map")

type boardSrc struct {
	info  BoardInfo
	t     catalog.TemplateSpec
	kind  string
	notes []*catalog.Note
}

// boards finds every locate map with regions: one board per region.
func (e *Engine) boards() ([]boardSrc, error) {
	rows, err := e.DB.Query(`SELECT DISTINCT kind_id FROM note WHERE status='active' ORDER BY kind_id`)
	if err != nil {
		return nil, err
	}
	var kinds []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return nil, err
		}
		kinds = append(kinds, k)
	}
	rows.Close()
	seen := map[string]bool{}
	var out []boardSrc
	for _, kid := range kinds {
		k, err := e.Cat.Kind(e.DB, kid)
		if err != nil {
			return nil, err
		}
		for _, name := range k.TemplateNames() {
			t := k.Templates[name]
			if t.Map == nil || t.Map.Mode != "locate" || t.Map.Near == "" {
				continue
			}
			all, err := e.Cat.NotesOfKind(e.DB, kid)
			if err != nil {
				return nil, err
			}
			regions := map[string]*boardSrc{}
			for _, n := range all {
				region := catalog.FieldString(n.Fields[t.Map.Near])
				if region == "" {
					continue
				}
				b := regions[region]
				if b == nil {
					b = &boardSrc{info: BoardInfo{Slug: catalog.Slug(region), Title: region}, t: t, kind: kid, notes: all}
					if len(t.Concepts) > 0 {
						b.info.Concept, _ = catalog.ExpandConcept(t.Concepts[0].ID, n.Fields)
					}
					regions[region] = b
				}
				b.info.Places++
			}
			for title, members := range t.Map.Groups {
				info := BoardInfo{Slug: "wide-" + catalog.Slug(title), Title: title}
				for _, name := range members {
					if r := regions[name]; r != nil && !slices.Contains(info.Regions, name) {
						info.Places += r.info.Places
						info.Regions = append(info.Regions, name)
					}
				}
				if len(info.Regions) > 1 && !seen[info.Slug] {
					seen[info.Slug] = true
					out = append(out, boardSrc{info: info, t: t, kind: kid, notes: all})
				}
			}
			for _, b := range regions {
				if b.info.Slug != "" && !seen[b.info.Slug] && b.info.Places > 1 {
					seen[b.info.Slug] = true
					out = append(out, *b)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].info.Title < out[j].info.Title })
	return out, nil
}

// scores reads every finished game, keyed by board slug.
func (e *Engine) scores() (map[string][]BoardScore, error) {
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: BoardFinished})
	if err != nil {
		return nil, err
	}
	out := map[string][]BoardScore{}
	for _, ev := range evs {
		var d struct {
			Board   string `json:"board"`
			Found   int    `json:"found"`
			Total   int    `json:"total"`
			Seconds int    `json:"seconds"`
			Mode    string `json:"mode"`
			Wrong   int    `json:"wrong"`
		}
		if ev.DataInto(&d) == nil && d.Board != "" {
			k := d.Board
			if d.Mode == BoardErase {
				k += "#" + BoardErase
			}
			out[k] = append(out[k], BoardScore{Found: d.Found, Total: d.Total, Seconds: d.Seconds, Wrong: d.Wrong, At: ev.TS})
		}
	}
	return out, nil
}

func best(s []BoardScore) *BoardScore {
	var b *BoardScore
	for i := range s {
		x := &s[i]
		// Compare by share found, then time; a board can grow between games.
		if b == nil || x.Found*b.Total > b.Found*x.Total || (x.Found*b.Total == b.Found*x.Total && x.Seconds < b.Seconds) {
			b = x
		}
	}
	return b
}

// Boards lists every region map with your best result.
func (e *Engine) Boards() ([]BoardInfo, error) {
	src, err := e.boards()
	if err != nil {
		return nil, err
	}
	sc, err := e.scores()
	if err != nil {
		return nil, err
	}
	out := make([]BoardInfo, len(src))
	for i, b := range src {
		out[i] = b.info
		out[i].Best = best(sc[b.info.Slug])
		out[i].Plays = len(sc[b.info.Slug])
		out[i].EraseBest = best(sc[b.info.Slug+"#"+BoardErase])
		out[i].ErasePlays = len(sc[b.info.Slug+"#"+BoardErase])
	}
	return out, nil
}

func (e *Engine) board(slug string) (*boardSrc, error) {
	src, err := e.boards()
	if err != nil {
		return nil, err
	}
	for i := range src {
		if src[i].info.Slug == slug {
			return &src[i], nil
		}
	}
	return nil, ErrNoBoard
}

// Board lays out one region for a game. Looking at it records nothing.
func (e *Engine) Board(slug string) (*BoardGame, error) {
	b, err := e.board(slug)
	if err != nil {
		return nil, err
	}
	regions := b.info.Regions
	if len(regions) == 0 {
		regions = []string{b.info.Title}
	}
	m, places := exercise.Board(b.notes, b.t, regions...)
	if m == nil {
		return nil, ErrNoBoard
	}
	sc, err := e.scores()
	if err != nil {
		return nil, err
	}
	g := &BoardGame{BoardInfo: b.info, Map: m, Places: places}
	g.Places = places
	g.BoardInfo.Places = len(places)
	g.Best = best(sc[slug])
	g.Plays = len(sc[slug])
	g.EraseBest = best(sc[slug+"#"+BoardErase])
	g.ErasePlays = len(sc[slug+"#"+BoardErase])
	return g, nil
}

// FinishBoard records a game: which places were named (or, erasing, picked
// out within three tries), how long it took and, erasing, the wrong clicks.
// Unknown ids are refused rather than counted.
func (e *Engine) FinishBoard(actor, slug, mode string, found []string, seconds, wrong int, gaveUp bool) (*BoardScore, error) {
	if mode != BoardName && mode != BoardErase {
		return nil, errors.New("unknown map game")
	}
	g, err := e.Board(slug)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, p := range g.Places {
		in[p.ID] = true
	}
	got := map[string]bool{}
	for _, id := range found {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		if !in[id] {
			return nil, errors.New("that place isn't on this map")
		}
		got[id] = true
	}
	named, missed := []string{}, []string(nil)
	for _, p := range g.Places {
		if got[p.ID] {
			named = append(named, p.ID)
		} else {
			missed = append(missed, p.ID)
		}
	}
	seconds = min(max(seconds, 0), 24*3600)
	ev := &ledger.Event{Verb: BoardFinished, ConceptID: g.Concept}
	data := map[string]any{"board": slug, "title": g.Title, "found": len(got), "total": len(g.Places),
		"seconds": seconds, "gave_up": gaveUp, "got": named, "missed": missed}
	if mode == BoardErase {
		wrong = min(max(wrong, 0), 100000)
		data["mode"], data["wrong"] = mode, wrong
	} else {
		wrong = 0
	}
	ev.SetData(data)
	if _, err := e.AppendEvent(actor, ev); err != nil {
		return nil, err
	}
	return &BoardScore{Found: len(got), Total: len(g.Places), Seconds: seconds, Wrong: wrong}, nil
}
