package engine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sort"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/oklog/ulid/v2"
)

// BoardFinished records one map game. It is unscored: no card, grade or
// review, so it never moves tested accuracy, skill or the schedule.
//
// Version 1 saved only the places found and a "missed" list that includes
// places never touched. Version 2 saves the moves; see FinishBoard.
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
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: BoardFinished, Live: true})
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

// eraseTries is how many wrong clicks it takes to be shown the place.
const eraseTries = 3

// BoardTurn is one move in a map game.
type BoardTurn struct {
	// Do is pick or skip when erasing; name, guess or point when naming.
	Do    string `json:"do"`
	Place string `json:"place,omitempty"` // asked for, named or pointed at
	Got   string `json:"got,omitempty"`   // the place clicked
	Text  string `json:"text,omitempty"`  // what was typed
	MS    int64  `json:"ms"`              // since the first move
}

// BoardRun is a finished game as the page reports it. Run is made when the
// page is dealt; Places is what was on that map, which a later pack update
// may have changed.
type BoardRun struct {
	Run     string
	Board   string
	Mode    string
	Places  []string
	Turns   []BoardTurn
	Seconds int
	GaveUp  bool
}

// boardResult says how each place on the map ended up.
type boardResult struct {
	Got    []string `json:"got"`              // named, or picked within three tries
	Missed []string `json:"missed"`           // asked for and shown after three wrong clicks
	Hinted []string `json:"hinted,omitempty"` // pointed out while naming
	Left   []string `json:"left"`             // neither: not reached, skipped or not named
	Wrong  int      `json:"wrong"`            // wrong clicks
}

// result works out a run from its moves, so a place that was never reached
// can't be mistaken for one that was missed.
func (r BoardRun) result() (boardResult, error) {
	bad := errors.New("that doesn't match this map game")
	out := boardResult{Got: []string{}, Missed: []string{}, Left: []string{}}
	on, wrong := map[string]bool{}, map[string]int{}
	for _, id := range r.Places {
		on[id] = true
	}
	for _, t := range r.Turns {
		if len(t.Text) > 400 || t.MS < 0 || t.Do != "guess" && !on[t.Place] || slices.Contains(out.Got, t.Place) {
			return out, bad
		}
		switch r.Mode + " " + t.Do {
		case "erase pick":
			switch {
			case !on[t.Got]:
				return out, bad
			case t.Got != t.Place && wrong[t.Place] >= eraseTries:
				return out, bad
			case t.Got != t.Place:
				out.Wrong++
				if wrong[t.Place]++; wrong[t.Place] == eraseTries {
					out.Missed = append(out.Missed, t.Place)
				}
			case wrong[t.Place] < eraseTries:
				out.Got = append(out.Got, t.Place)
			}
		case "name name":
			out.Got = append(out.Got, t.Place)
		case "name point":
			if !slices.Contains(out.Hinted, t.Place) {
				out.Hinted = append(out.Hinted, t.Place)
			}
		case "erase skip", "name guess":
		default:
			return out, bad
		}
	}
	for _, id := range r.Places {
		if !slices.Contains(out.Got, id) && !slices.Contains(out.Missed, id) {
			out.Left = append(out.Left, id)
		}
	}
	return out, nil
}

// FinishBoard records a game once: the places on the map, every move and
// what they add up to. Sending the same run again returns the saved result.
func (e *Engine) FinishBoard(actor string, r BoardRun) (*BoardScore, error) {
	if r.Mode != BoardName && r.Mode != BoardErase {
		return nil, errors.New("unknown map game")
	}
	if _, err := ulid.ParseStrict(r.Run); err != nil || len(r.Places) == 0 || len(r.Places) > 1000 || len(r.Turns) > 10000 {
		return nil, errors.New("this map game can't be saved; reload the page")
	}
	b, err := e.board(r.Board)
	if err != nil {
		return nil, err
	}
	res, err := r.result()
	if err != nil {
		return nil, err
	}
	r.Seconds = min(max(r.Seconds, 0), 24*3600)
	score := &BoardScore{Found: len(res.Got), Total: len(r.Places), Seconds: r.Seconds, Wrong: res.Wrong}
	err = e.Runner.Write(func(tx *model.Tx) error {
		var saved string
		err := tx.QueryRow(`SELECT data FROM event WHERE verb=? AND json_extract(data,'$.run')=?`, BoardFinished, r.Run).Scan(&saved)
		if err == nil {
			return json.Unmarshal([]byte(saved), score)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		seen := map[string]bool{}
		for _, id := range r.Places {
			// Retired is fine: the map may have changed since it was dealt.
			var ok bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM note WHERE id=? AND kind_id=?)`, id, b.kind).Scan(&ok); err != nil {
				return err
			}
			if !ok || seen[id] {
				return errors.New("that place isn't on this map")
			}
			seen[id] = true
		}
		ev := &ledger.Event{Actor: actor, Verb: BoardFinished, V: 2, ConceptID: b.info.Concept, TS: e.Now().UnixMilli()}
		ev.SetData(struct {
			Run    string `json:"run"`
			Rules  string `json:"rules"`
			Board  string `json:"board"`
			Title  string `json:"title"`
			Mode   string `json:"mode"`
			Found  int    `json:"found"`
			Total  int    `json:"total"`
			Secs   int    `json:"seconds"`
			GaveUp bool   `json:"gave_up"`
			boardResult
			Places []string    `json:"places"`
			Turns  []BoardTurn `json:"turns"`
		}{r.Run, r.Mode + "/v1", r.Board, b.info.Title, r.Mode, score.Found, score.Total, r.Seconds, r.GaveUp, res, r.Places, r.Turns})
		return tx.Emit(ev)
	})
	if err != nil {
		return nil, err
	}
	return score, nil
}
