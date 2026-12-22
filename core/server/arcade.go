package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"slices"
	"sort"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

// The arcade strip puts a few games one tap away, and Surprise me picks
// one for you. Showing the strip never writes; only pressing a tile starts.

type arcadeTile struct {
	Title, Detail string
	// A deck game starts with POST /games; a map is a plain link.
	Deck, Mode string
	Href       string
	Post       string // starts with a plain POST
}

var gameModes = []struct{ ID, Title string }{{"sprint", "Sprint"}, {"pairs", "Match pairs"}, {"batch", "Learn a batch"}}

// deckPlays counts recent starts per deck and mode, read from the start
// payloads so no game has to be replayed.
func (s *Server) deckPlays() (map[string]int, error) {
	starts, err := ledger.List(s.E.DB, ledger.Filter{Verb: ledger.GameStarted, Desc: true, Limit: 200})
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, ev := range starts {
		var g struct {
			Deck engine.Deck `json:"deck"`
			Mode string      `json:"mode"`
		}
		if json.Unmarshal(ev.Data, &g) == nil {
			out[g.Deck.ID]++
			out[g.Deck.ID+"#"+g.Mode]++
		}
	}
	return out, nil
}

// arcadeTiles suggests up to two deck games, each in its least-played mode
// and never the same mode twice, and the big map erased least often.
func (s *Server) arcadeTiles() ([]arcadeTile, error) {
	decks, err := s.E.GameDecks()
	if err != nil {
		return nil, err
	}
	plays, err := s.deckPlays()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(decks))
	for id := range decks {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if plays[ids[i]] != plays[ids[j]] {
			return plays[ids[i]] < plays[ids[j]]
		}
		return ids[i] < ids[j]
	})
	var out []arcadeTile
	used := map[string]bool{}
	learn, err := s.E.LearnNext("")
	if err != nil {
		return nil, err
	}
	if learn != nil {
		used["batch"] = true
		out = append(out, arcadeTile{Title: "Learn something new", Detail: learn.Title, Deck: learn.ID, Mode: "batch"})
		ids = slices.DeleteFunc(ids, func(id string) bool { return id == learn.ID })
	}
	for _, id := range ids[:min(2-len(out), len(ids))] {
		d := decks[id]
		best := ""
		for _, m := range gameModes {
			if used[m.ID] || m.ID == "pairs" && d.Count < 2 {
				continue
			}
			if best == "" || plays[id+"#"+m.ID] < plays[id+"#"+best] {
				best = m.ID
			}
		}
		used[best] = true
		out = append(out, arcadeTile{Title: modeTitle(best), Detail: d.Title, Deck: id, Mode: best})
	}
	boards, err := s.E.Boards()
	if err != nil {
		return nil, err
	}
	if b := leastErased(boards); b != nil {
		out = append(out, arcadeTile{Title: "Erase the map", Detail: b.Title, Href: "/maps/" + b.Slug + "/erase"})
	}
	chain, err := s.chainLauncher()
	if err != nil {
		return nil, err
	}
	if chain != nil {
		tile := arcadeTile{Title: "Border chain", Detail: "Cross the map by land", Post: "/chain"}
		if c := chain.Open; c != nil {
			tile.Detail, tile.Href = c.From+" → "+c.To, "/chain/"+c.ID
		}
		out = append(out, tile)
	}
	higher, err := s.higherLauncher()
	if err != nil {
		return nil, err
	}
	if higher != nil {
		tile := arcadeTile{Title: "Higher or lower", Detail: higher.Offer.Measure, Post: "/higher"}
		if h := higher.Open; h != nil {
			tile.Href = "/higher/" + h.ID
		}
		out = append(out, tile)
	}
	return out, nil
}

func modeTitle(id string) string {
	for _, m := range gameModes {
		if m.ID == id {
			return m.Title
		}
	}
	return id
}

// leastErased prefers the big multi-region maps, then the fewest plays.
func leastErased(boards []engine.BoardInfo) *engine.BoardInfo {
	var best *engine.BoardInfo
	for i := range boards {
		b := &boards[i]
		if best == nil || len(b.Regions) > 0 && len(best.Regions) == 0 ||
			(len(b.Regions) > 0) == (len(best.Regions) > 0) && b.ErasePlays < best.ErasePlays {
			best = b
		}
	}
	return best
}

func init() {
	RegisterPanel(Panel{Name: "arcade", Data: func(s *Server, h *HomeCtx) (any, error) {
		tiles, err := s.arcadeTiles()
		if err != nil || len(tiles) == 0 {
			return nil, err
		}
		return tiles, nil
	}})
}

var errNothingToAsk = errors.New("no cards to ask right now")

// handleSurprise starts something at random: a mixed round, a deck game, a
// map, a border chain or higher or lower. It only offers what this instance can actually play.
func (s *Server) handleSurprise(w http.ResponseWriter, r *http.Request) error {
	type pick func() (string, error)
	// One kind at a time (round, deck game, map, …), so the many deck and mode
	// combinations don't crowd out the rest.
	var kinds [][]pick
	open, err := s.E.OpenSession()
	if err != nil {
		return err
	}
	// A round already in progress stays put: never replace it by surprise.
	if open == nil && s.E.HasContent() {
		kinds = append(kinds, []pick{func() (string, error) {
			st, err := s.E.StartSessionWith("me", engine.StartOptions{ReplaceOpen: true, Via: "page"})
			if err != nil {
				return "", err
			}
			card, err := s.E.Advance("me", st.ID)
			if err == nil && card == nil {
				err = errNothingToAsk
			}
			return "/play", err
		}})
	}
	decks, err := s.E.GameDecks()
	if err != nil {
		return err
	}
	var games []pick
	for _, d := range decks {
		for _, m := range gameModes {
			if m.ID == "pairs" && d.Count < 2 {
				continue
			}
			games = append(games, func() (string, error) {
				id, err := s.E.StartGame(d.ID, m.ID)
				return "/games/" + id, err
			})
		}
	}
	kinds = append(kinds, games)
	boards, err := s.E.Boards()
	if err != nil {
		return err
	}
	big := slices.ContainsFunc(boards, func(b engine.BoardInfo) bool { return len(b.Regions) > 0 })
	var maps []pick
	for _, b := range boards {
		if big == (len(b.Regions) > 0) { // the big maps, when there are any
			maps = append(maps, func() (string, error) { return "/maps/" + b.Slug + "/erase", nil })
		}
	}
	kinds = append(kinds, maps)
	chain, err := s.chainLauncher()
	if err != nil {
		return err
	}
	if chain != nil {
		kinds = append(kinds, []pick{func() (string, error) {
			if chain.Open != nil {
				return "/chain/" + chain.Open.ID, nil
			}
			id, err := s.E.StartChain()
			return "/chain/" + id, err
		}})
	}
	higher, err := s.higherLauncher()
	if err != nil {
		return err
	}
	if higher != nil {
		kinds = append(kinds, []pick{func() (string, error) {
			if higher.Open != nil {
				return "/higher/" + higher.Open.ID, nil
			}
			id, err := s.E.StartHigher()
			return "/higher/" + id, err
		}})
	}
	// A deck that can't deal (say, no pairs) falls through to the next.
	for _, k := range rand.Perm(len(kinds)) {
		for _, i := range rand.Perm(len(kinds[k])) {
			to, err := kinds[k][i]()
			if err == nil {
				http.Redirect(w, r, to, http.StatusSeeOther)
				return nil
			}
			if !errors.Is(err, errNothingToAsk) && !errors.Is(err, engine.ErrNoPairs) && !errors.Is(err, engine.ErrGameAction) && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
	}
	http.Redirect(w, r, "/play", http.StatusSeeOther)
	return nil
}
