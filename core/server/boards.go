package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

// Map games on the same regions: name every place by typing it, or erase
// the map by clicking each place it asks for.

type boardsData struct {
	List []engine.BoardInfo
	Wide []engine.BoardInfo
	Game *engine.BoardGame
	// Erase is the click-the-named-place mode.
	Erase bool
	// Places is the game's answer list for the page script.
	Places template.JS
	// Run identifies this deal, so saving it twice records it once.
	Run string
}

func (s *Server) handleBoards(w http.ResponseWriter, r *http.Request) error {
	list, err := s.E.Boards()
	if err != nil {
		return err
	}
	d := s.base("boards")
	d.Boards = &boardsData{}
	for _, b := range list {
		if len(b.Regions) > 0 {
			d.Boards.Wide = append(d.Boards.Wide, b)
		} else {
			d.Boards.List = append(d.Boards.List, b)
		}
	}
	d.Notice = r.URL.Query().Get("notice")
	return s.render(w, "layout", d)
}

func (s *Server) handleBoard(w http.ResponseWriter, r *http.Request) error {
	return s.boardPage(w, r, false)
}

func (s *Server) handleErase(w http.ResponseWriter, r *http.Request) error {
	return s.boardPage(w, r, true)
}

func (s *Server) boardPage(w http.ResponseWriter, r *http.Request, erase bool) error {
	g, err := s.E.Board(r.PathValue("slug"))
	if errors.Is(err, engine.ErrNoBoard) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		return err
	}
	places, err := json.Marshal(g.Places)
	if err != nil {
		return err
	}
	d := s.base("boards")
	d.Boards = &boardsData{Game: g, Places: template.JS(places), Erase: erase, Run: ledger.NewID()}
	return s.render(w, "layout", d)
}

func (s *Server) handleBoardFinish(w http.ResponseWriter, r *http.Request) error {
	slug := r.PathValue("slug")
	secs, _ := strconv.Atoi(r.FormValue("seconds"))
	mode := r.FormValue("mode")
	run := engine.BoardRun{Run: r.FormValue("run"), Board: slug, Mode: mode, Seconds: secs, GaveUp: r.FormValue("gave_up") == "1"}
	if f := r.FormValue("places"); f != "" {
		run.Places = strings.Split(f, ",")
	}
	if err := json.Unmarshal([]byte(r.FormValue("turns")), &run.Turns); err != nil {
		return userError{errors.New("this map game can't be saved; reload the page")}
	}
	sc, err := s.E.FinishBoard("me", run)
	if errors.Is(err, engine.ErrNoBoard) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		return userError{err}
	}
	msg := fmt.Sprintf("Saved: %d of %d in %s.", sc.Found, sc.Total, clock(sc.Seconds))
	if mode == engine.BoardErase {
		clicks := "wrong clicks"
		if sc.Wrong == 1 {
			clicks = "wrong click"
		}
		msg = fmt.Sprintf("Saved: %d of %d picked out in %s, %d %s.", sc.Found, sc.Total, clock(sc.Seconds), sc.Wrong, clicks)
	}
	return redirectNotice(w, r, "/maps", msg)
}

func clock(secs int) string {
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}
