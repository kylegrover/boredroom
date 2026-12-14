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
)

// Naming games: clear a region by typing every place in it.

type boardsData struct {
	List []engine.BoardInfo
	Wide []engine.BoardInfo
	Game *engine.BoardGame
	// Places is the game's answer list for the page script.
	Places template.JS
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
	d.Boards = &boardsData{Game: g, Places: template.JS(places)}
	return s.render(w, "layout", d)
}

func (s *Server) handleBoardFinish(w http.ResponseWriter, r *http.Request) error {
	slug := r.PathValue("slug")
	secs, _ := strconv.Atoi(r.FormValue("seconds"))
	var found []string
	if f := strings.TrimSpace(r.FormValue("found")); f != "" {
		found = strings.Split(f, ",")
	}
	sc, err := s.E.FinishBoard("me", slug, found, secs, r.FormValue("gave_up") == "1")
	if errors.Is(err, engine.ErrNoBoard) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		return userError{err}
	}
	return redirectNotice(w, r, "/maps", fmt.Sprintf("Saved: %d of %d in %s.", sc.Found, sc.Total, clock(sc.Seconds)))
}

func clock(secs int) string {
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}
