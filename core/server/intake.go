package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/session"
)

func (s *Server) handleIntake(w http.ResponseWriter, r *http.Request) error {
	d := s.base("intake")
	all, err := s.E.Intakes()
	if err != nil {
		return err
	}
	if id := r.PathValue("id"); id != "" {
		i, ok := all[id]
		if !ok {
			http.NotFound(w, r)
			return nil
		}
		d.Intake = &i
		if r.URL.Query().Get("saved") == "1" {
			d.Notice = "Draft saved."
		}
	} else {
		d.Intakes = all
		d.Discoveries, err = session.Discoveries(s.E.DB)
		if err != nil {
			return err
		}
	}
	return s.render(w, "layout", d)
}

func (s *Server) saveIntake(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		return userError{engine.ErrIntakeInvalid}
	}
	answers := map[string][]string{}
	for k, v := range r.PostForm {
		if id, ok := strings.CutPrefix(k, "q."); ok {
			answers[id] = v
		}
	}
	action := r.PostForm.Get("action")
	err := s.E.SaveIntake(r.PathValue("id"), r.PostForm.Get("revision"), action, answers)
	if errors.Is(err, engine.ErrIntakeChanged) {
		http.Error(w, err.Error(), http.StatusConflict)
		return nil
	}
	if errors.Is(err, engine.ErrIntakeInvalid) {
		return userError{err}
	}
	if err != nil {
		return err
	}
	dest := "/intake/" + r.PathValue("id")
	if action == "save" {
		dest += "?saved=1"
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
	return nil
}
