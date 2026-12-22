package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

type gamesData struct {
	Decks     map[string]engine.Deck
	Chain     *chainLauncher
	Higher    *higherLauncher
	Recent    []*engine.Game
	Run       *engine.Game
	Remaining int64
}

func (g *gamesData) Seconds() int { return int((g.Remaining + 999) / 1000) }

func (s *Server) handleGames(w http.ResponseWriter, r *http.Request) error {
	d := s.base("games")
	g := &gamesData{}
	d.Games = g
	if id := r.PathValue("id"); id != "" {
		run, err := s.E.Game(id)
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, engine.ErrGameAction) {
			http.NotFound(w, r)
			return nil
		}
		if err != nil {
			return err
		}
		g.Run = run
		g.Remaining = max(0, run.Deadline-s.E.Now().UnixMilli())
		if r.Header.Get("X-Game-Fragment") == "1" {
			return s.render(w, "game-run", g)
		}
	} else {
		decks, err := s.E.GameDecks()
		if err != nil {
			return err
		}
		g.Decks = decks
		d.Outline, err = s.E.TodayOutline()
		if err != nil {
			return err
		}
		if g.Chain, err = s.chainLauncher(); err != nil {
			return err
		}
		if g.Higher, err = s.higherLauncher(); err != nil {
			return err
		}
		starts, err := ledger.List(s.E.DB, ledger.Filter{Verb: ledger.GameStarted, Desc: true, Limit: 5})
		if err != nil {
			return err
		}
		for _, start := range starts {
			run, err := s.E.Game(start.ID)
			if err != nil {
				return err
			}
			g.Recent = append(g.Recent, run)
		}
	}
	return s.render(w, "layout", d)
}

func (s *Server) playGame(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := r.ParseForm(); err != nil {
		return userError{engine.ErrGameAction}
	}
	id := r.PathValue("id")
	var err error
	if id == "" {
		id, err = s.E.StartGame(r.PostForm.Get("deck"), r.PostForm.Get("mode"))
	} else {
		index, parseErr := strconv.Atoi(r.PostForm.Get("index"))
		action := r.PostForm.Get("action")
		if parseErr != nil && action != "finish" {
			return userError{engine.ErrGameAction}
		}
		err = s.E.PlayGame(id, r.PostForm.Get("turn"), action, index, r.PostForm.Get("guess"))
	}
	if errors.Is(err, engine.ErrNoPairs) {
		return userError{err}
	}
	if errors.Is(err, engine.ErrIncompleteGuess) {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	if errors.Is(err, engine.ErrGameAction) || errors.Is(err, sql.ErrNoRows) {
		return userError{engine.ErrGameAction}
	}
	// Stale form or retried POST: show the already committed turn.
	if err != nil && !errors.Is(err, engine.ErrGameTurn) {
		return err
	}
	http.Redirect(w, r, "/games/"+id, http.StatusSeeOther)
	return nil
}
