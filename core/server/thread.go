package server

import (
	"errors"
	"net/http"

	"github.com/kylegrover/boredroom/core/engine"
)

func init() {
	RegisterPanel(Panel{Name: "thread", Data: func(s *Server, h *HomeCtx) (any, error) {
		q, err := s.E.ThreadOffer()
		if err != nil {
			return nil, err
		}
		pending, err := s.E.PendingThreads()
		if err != nil || q == nil && len(pending) == 0 {
			return nil, err
		}
		return struct {
			Offer   *engine.Offer
			Pending []engine.Thread
		}{q, pending}, nil
	}})
}

func (s *Server) threadPages(m *http.ServeMux) {
	m.HandleFunc("GET /thread/{id}", s.page(s.handleThread))
	m.HandleFunc("POST /thread/{id}", s.page(s.handleThread))
	m.HandleFunc("POST /thread", s.page(s.handleThread))
}

func (s *Server) handleThread(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	var t *engine.Thread
	var err error
	switch {
	case r.Method != "POST":
		t, err = s.E.Thread(id)
	case id == "":
		t, err = s.E.AnswerOffer("me", r.FormValue("offer"), r.FormValue("answer"), r.FormValue("action") == "reveal")
	default:
		t, err = s.E.StepThread("me", id, r.FormValue("action"))
	}
	if errors.Is(err, engine.ErrThreadChanged) {
		w.WriteHeader(http.StatusConflict)
		return s.render(w, "layout", s.base("thread"))
	}
	if err != nil {
		return userError{err}
	}
	if r.Method == "POST" {
		http.Redirect(w, r, "/thread/"+t.ID, http.StatusSeeOther)
		return nil
	}
	d := s.base("thread")
	d.Thread = t
	return s.render(w, "layout", d)
}

func threadResponse(t *engine.Thread, err error) (any, error) {
	if errors.Is(err, engine.ErrThreadChanged) {
		return nil, httpError{409, err}
	}
	return t, err
}
func (s *Server) threadAPI(m *http.ServeMux) {
	m.HandleFunc("GET /api/v1/thread", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q, err := s.E.ThreadOffer()
		if q == nil {
			return map[string]bool{"empty": true}, err
		}
		return q, err
	}))
	m.HandleFunc("GET /api/v1/thread/pending", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		items, err := s.E.PendingThreads()
		return map[string]any{"items": items}, err
	}))
	m.HandleFunc("GET /api/v1/thread/{id}", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return threadResponse(s.E.Thread(r.PathValue("id")))
	}))
	m.HandleFunc("POST /api/v1/thread", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Offer, Answer string
			Reveal        bool
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return threadResponse(s.E.AnswerOffer(tokenFrom(r).Actor, in.Offer, in.Answer, in.Reveal))
	}))
	m.HandleFunc("POST /api/v1/thread/{id}", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct{ Action string }
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return threadResponse(s.E.StepThread(tokenFrom(r).Actor, r.PathValue("id"), in.Action))
	}))
}
