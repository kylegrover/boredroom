package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/kylegrover/boredroom/core/backup"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/session"
)

type ctxKey struct{}

// tokenFrom reads the token that authenticated this request.
func tokenFrom(r *http.Request) *engine.Token {
	t, _ := r.Context().Value(ctxKey{}).(*engine.Token)
	return t
}

// api wraps an API handler: a bearer token with the scope is required,
// and errors come back as JSON.
func (s *Server) api(scope string, h func(http.ResponseWriter, *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		auth := r.Header.Get("Authorization")
		secret, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || secret == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="api"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "a bearer token is required"})
			return
		}
		t, err := s.E.Authenticate(strings.TrimSpace(secret))
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
			return
		}
		if !t.Has(scope) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "this token lacks the " + scope + " scope"})
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, t))
		r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
		out, err := h(w, r)
		if err != nil {
			status := http.StatusBadRequest
			var he httpError
			if errors.As(err, &he) {
				status = he.status
			}
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		if out != nil {
			writeJSON(w, http.StatusOK, out)
		}
	}
}

type httpError struct {
	status int
	error
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("read body: %w", err)
	}
	return nil
}

func (s *Server) apiRoutes() {
	s.threadAPI(s.mux)
	m := s.mux
	m.HandleFunc("GET /api/v1/whoami", s.api("read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		t := tokenFrom(r)
		return map[string]any{"actor": t.Actor, "scopes": t.Scopes}, nil
	}))
	m.HandleFunc("GET /api/v1/summary", s.api("read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.E.LearnerSummary()
	}))
	m.HandleFunc("GET /api/v1/concepts", s.api("read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.E.Cat.Concepts(s.E.DB, r.URL.Query().Get("prefix"))
	}))
	m.HandleFunc("GET /api/v1/sources", s.api("read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.E.Cat.Sources(s.E.DB)
	}))
	m.HandleFunc("GET /api/v1/cards/{id}", s.api("read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		l, err := exercise.Load(s.E.DB, s.E.Cat, r.PathValue("id"))
		if err != nil {
			return nil, httpError{http.StatusNotFound, errors.New("no such card")}
		}
		return map[string]any{"card": l.Card, "note": l.Note, "template": l.T}, nil
	}))

	// Sessions: an API client can run the same finite rounds the page does.
	m.HandleFunc("POST /api/v1/sessions", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Extra bool   `json:"extra"`
			Topic string `json:"topic"` // concept id: only cards under it
		}
		if r.ContentLength > 0 {
			if err := decode(r, &in); err != nil {
				return nil, err
			}
		}
		return s.E.StartSessionWith(tokenFrom(r).Actor, engine.StartOptions{Extra: in.Extra, Via: "api", Topic: in.Topic})
	}))
	m.HandleFunc("GET /api/v1/sessions/{sid}", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		st, err := session.Get(s.E.DB, r.PathValue("sid"))
		if err != nil {
			return nil, httpError{http.StatusNotFound, errors.New("no such session")}
		}
		return st, nil
	}))
	current := func(w http.ResponseWriter, r *http.Request) (any, error) {
		var shown *engine.Shown
		var done bool
		var err error
		if r.Method == http.MethodPost {
			shown, err = s.E.Advance(tokenFrom(r).Actor, r.PathValue("sid"))
			done = shown == nil
		} else {
			shown, done, err = s.E.Peek(r.PathValue("sid"))
		}
		if err != nil {
			return nil, err
		}
		if shown == nil {
			return map[string]any{"done": done}, nil
		}
		return map[string]any{"done": false, "attempt_id": shown.Session.AttemptID, "position": shown.Position, "pool": shown.Pool, "card": shown.View.Question()}, nil
	}
	m.HandleFunc("GET /api/v1/sessions/{sid}/current", s.api("learn", current))
	m.HandleFunc("POST /api/v1/sessions/{sid}/advance", s.api("learn", current))
	m.HandleFunc("POST /api/v1/sessions/{sid}/respond", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			AttemptID  string   `json:"attempt_id"`
			Action     string   `json:"action"`
			Value      string   `json:"value"`
			Values     []string `json:"values"`
			Self       int      `json:"self"`
			RemindDays int      `json:"remind_days"`
			Rating     string   `json:"rating"`
			Direction  string   `json:"direction"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if in.Action == "" {
			in.Action = "answer"
		}
		out, err := s.E.Respond(tokenFrom(r).Actor, r.PathValue("sid"), in.AttemptID, engine.Action{
			Kind: in.Action, RemindDays: in.RemindDays, Rating: in.Rating, Direction: in.Direction,
			Response: exercise.Response{Value: in.Value, Values: in.Values, Self: in.Self},
		})
		if errors.Is(err, engine.ErrStaleCard) || errors.Is(err, engine.ErrSessionEnded) {
			return nil, httpError{http.StatusConflict, err}
		}
		return out, err
	}))
	m.HandleFunc("POST /api/v1/sessions/{sid}/end", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := s.E.EndSession(tokenFrom(r).Actor, r.PathValue("sid"), "ended"); err != nil {
			return nil, err
		}
		return session.Get(s.E.DB, r.PathValue("sid"))
	}))
	m.HandleFunc("POST /api/v1/steer", s.api("learn", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Concept   string `json:"concept"`
			Direction string `json:"direction"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, s.E.Steer(tokenFrom(r).Actor, in.Concept, in.Direction)
	}))

	// The ledger.
	m.HandleFunc("GET /api/v1/events", s.api("read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		q := r.URL.Query()
		f := ledger.Filter{After: q.Get("after"), Verb: q.Get("verb"), Actor: q.Get("actor"),
			CardID: q.Get("card"), ConceptID: q.Get("concept"), SessionID: q.Get("session"), Limit: 500}
		if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n <= 5000 {
			f.Limit = n
		}
		evs, err := ledger.List(s.E.DB, f)
		if err != nil {
			return nil, err
		}
		if evs == nil {
			evs = []*ledger.Event{}
		}
		return map[string]any{"events": evs}, nil
	}))
	m.HandleFunc("POST /api/v1/events", s.api("events", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var ev ledger.Event
		if err := decode(r, &ev); err != nil {
			return nil, err
		}
		id, err := s.E.AppendEvent(tokenFrom(r).Actor, &ev)
		if errors.Is(err, engine.ErrDuplicateObservation) {
			return nil, httpError{http.StatusConflict, err}
		}
		if err != nil {
			return nil, err
		}
		return map[string]string{"id": id}, nil
	}))
	m.HandleFunc("POST /api/v1/events/{id}/void", s.api("events", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Reason string `json:"reason"`
		}
		if r.ContentLength > 0 {
			if err := decode(r, &in); err != nil {
				return nil, err
			}
		}
		t := tokenFrom(r)
		actor := t.Actor
		if t.Has("admin") {
			actor = "me"
		}
		return map[string]bool{"ok": true}, s.E.Void(actor, r.PathValue("id"), in.Reason)
	}))
	m.HandleFunc("GET /api/v1/export/ledger.jsonl", s.api("read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", `attachment; filename="ledger.jsonl"`)
		_, err := backup.ExportJSONL(s.E.DB, w)
		return nil, err
	}))

	// Settings.
	m.HandleFunc("GET /api/v1/config", s.api("read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		cur, err := config.Current(s.E.DB)
		if err != nil {
			return nil, err
		}
		eff, err := config.Effective(s.E.DB)
		if err != nil {
			return nil, err
		}
		return map[string]any{"set": cur, "effective": eff}, nil
	}))
	m.HandleFunc("PATCH /api/v1/config", s.api("config", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in map[string]any
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		changes, err := s.E.SetConfig(tokenFrom(r).Actor, in, false)
		if err != nil {
			return nil, err
		}
		if changes == nil {
			changes = []config.Change{}
		}
		return map[string]any{"changes": changes}, nil
	}))

	// Submission is inert. Only an explicit admin decision publishes notes.
	m.HandleFunc("PUT /api/v1/catalog/{source}", s.api("propose", func(w http.ResponseWriter, r *http.Request) (any, error) {
		actor := tokenFrom(r).Actor
		if r.PathValue("source") != actor {
			return nil, httpError{http.StatusForbidden, errors.New("propose only under your own source")}
		}
		var in engine.Draft
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		return s.E.SubmitDraft(actor, in)
	}))
	m.HandleFunc("GET /api/v1/proposals/{id}", s.api("admin", func(w http.ResponseWriter, r *http.Request) (any, error) { return s.E.Proposal(r.PathValue("id")) }))
	m.HandleFunc("POST /api/v1/proposals/{id}/{action}", s.api("admin", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := s.E.ReviewDraft(tokenFrom(r).Actor, r.PathValue("id"), r.PathValue("action"))
		if errors.Is(err, engine.ErrProposalConflict) {
			return nil, httpError{http.StatusConflict, err}
		}
		return p, err
	}))
}
