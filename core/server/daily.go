package server

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/kylegrover/boredroom/core/engine"
)

func (s *Server) startOutline(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	if err := r.ParseForm(); err != nil {
		return userError{engine.ErrGameAction}
	}
	id, err := s.E.StartOutline(r.PostForm.Get("after"))
	if errors.Is(err, engine.ErrNoOutline) || errors.Is(err, sql.ErrNoRows) || errors.Is(err, engine.ErrGameAction) {
		http.Redirect(w, r, "/games", http.StatusSeeOther)
		return nil
	}
	if err != nil {
		return err
	}
	http.Redirect(w, r, "/daily/"+id, http.StatusSeeOther)
	return nil
}

func (s *Server) outlinePage(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		if err := r.ParseForm(); err != nil {
			return userError{engine.ErrGameAction}
		}
		f := r.PostForm
		err := s.E.PlayOutline(id, f.Get("turn"), f.Get("action"), f.Get("guess"))
		if errors.Is(err, engine.ErrNoOutline) || errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return nil
		}
		next := "/daily/" + id
		switch {
		case errors.Is(err, engine.ErrRepeatedGuess):
			next += "?notice=repeat"
		case errors.Is(err, engine.ErrGameAction):
			next += "?notice=invalid"
		case err != nil && !errors.Is(err, engine.ErrGameTurn):
			return err
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return nil
	}
	p, err := s.E.Outline(id)
	if errors.Is(err, engine.ErrNoOutline) || errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		return err
	}
	d := s.base("daily")
	d.Outline = p
	switch r.URL.Query().Get("notice") {
	case "repeat":
		d.Notice = "Already guessed. Try another country."
	case "invalid":
		d.Notice = "Enter a country name to guess."
	}
	d.RecentOutlines, err = s.E.RecentOutlines()
	if err != nil {
		return err
	}
	return s.render(w, "layout", d)
}

func (s *Server) outlinePicture(w http.ResponseWriter, r *http.Request) {
	p, err := s.E.Outline(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.packPicture(w, r, p.Pack, p.Revision, p.File)
}
