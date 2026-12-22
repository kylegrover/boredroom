package server

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/kylegrover/boredroom/core/engine"
)

type higherPage struct {
	Run  *engine.Higher
	Best int
}

type higherLauncher struct {
	Offer, Open *engine.Higher
	Best        int
}

func (s *Server) higherLauncher() (*higherLauncher, error) {
	offer, open, best, err := s.E.HigherReady()
	if err != nil || offer == nil {
		return nil, err
	}
	return &higherLauncher{offer, open, best}, nil
}

func (s *Server) startHigher(w http.ResponseWriter, r *http.Request) error {
	id, err := s.E.StartHigher()
	if errors.Is(err, engine.ErrNoHigher) {
		http.Redirect(w, r, "/games", http.StatusSeeOther)
		return nil
	}
	if err != nil {
		return err
	}
	http.Redirect(w, r, "/higher/"+id, http.StatusSeeOther)
	return nil
}

func (s *Server) higherPage(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		if err := r.ParseForm(); err != nil {
			return userError{engine.ErrGameAction}
		}
		err := s.E.PlayHigher(id, r.PostForm.Get("turn"), r.PostForm.Get("guess"))
		if errors.Is(err, engine.ErrNoHigher) {
			http.NotFound(w, r)
			return nil
		}
		if err != nil && !errors.Is(err, engine.ErrGameTurn) && !errors.Is(err, engine.ErrGameAction) {
			return err
		}
		http.Redirect(w, r, "/higher/"+id, http.StatusSeeOther)
		return nil
	}
	h, err := s.E.Higher(id)
	if errors.Is(err, engine.ErrNoHigher) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		return err
	}
	_, _, best, err := s.E.HigherReady()
	if err != nil {
		return err
	}
	d := s.base("higher")
	d.Higher = &higherPage{h, best}
	return s.render(w, "layout", d)
}

// roughly writes an estimate the way you'd say it: three figures at most.
func roughly(v float64) string {
	if v <= 0 {
		return "0"
	}
	unit := math.Pow(10, math.Floor(math.Log10(v))-2)
	v = math.Round(v/unit) * unit
	for _, s := range []struct {
		size float64
		name string
	}{{1e12, " trillion"}, {1e9, " billion"}, {1e6, " million"}} {
		if v >= s.size {
			return strconv.FormatFloat(math.Round(v/s.size*100)/100, 'f', -1, 64) + s.name
		}
	}
	if v < 1000 {
		return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
	}
	n := strconv.FormatFloat(v, 'f', 0, 64)
	var b strings.Builder
	for i, c := range n {
		if i > 0 && (len(n)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}
