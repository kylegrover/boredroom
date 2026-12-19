package server

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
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
		case errors.Is(err, engine.ErrUnknownPlace):
			next += "?notice=place"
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
	if p.Target != nil {
		if p.Progress.End == "" {
			d.OutlineTrend = outlineTrend(p.Progress.Fixes)
			d.OutlineNames, err = s.E.OutlineNames(p)
			if err != nil {
				return err
			}
		} else {
			d.OutlineMap = mapOutline(p)
		}
	}
	switch r.URL.Query().Get("notice") {
	case "place":
		d.Notice = "Pick a country from the suggestions. No guess used."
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

func outlineTrend(fixes []engine.OutlineFix) string {
	if n := len(fixes); n >= 2 {
		delta := fixes[n-2].KM - fixes[n-1].KM
		if delta > 0 {
			return fmt.Sprintf("%d km closer", delta)
		}
		if delta < 0 {
			return fmt.Sprintf("%d km farther", -delta)
		}
		return "Same distance"
	}
	return ""
}

type outlinePin struct {
	Name           string
	Number         int
	X, Y           float64
	LabelX, LabelY float64
}

type outlineMap struct {
	WorldX, WorldY, Width, Height float64
	Guesses                       []outlinePin
	Answer                        outlinePin
}

// Fit the guesses and answer in a 720 × 360 frame. Unwrap longitudes
// around the answer and tile the base map at the date line.
func mapOutline(p *engine.Outline) *outlineMap {
	target := p.Target
	left, right, top, bottom := target.Lon, target.Lon, target.Lat, target.Lat
	m := &outlineMap{Answer: outlinePin{Name: target.Name, X: target.Lon, Y: target.Lat}}
	for i, g := range p.Progress.Fixes {
		if g.Name == target.Name {
			continue
		}
		x := target.Lon + math.Remainder(g.Lon-target.Lon, 360)
		left, right = min(left, x), max(right, x)
		top, bottom = max(top, g.Lat), min(bottom, g.Lat)
		m.Guesses = append(m.Guesses, outlinePin{Name: g.Name, Number: i + 1, X: x, Y: g.Lat})
	}
	scale := min(12.0, 640/max(1, right-left), 280/max(1, top-bottom))
	m.Width, m.Height = 360*scale, 180*scale
	m.WorldX = 360 - ((left+right)/2+180)*scale
	m.WorldY = 180 - (90-(top+bottom)/2)*scale
	project := func(pin *outlinePin) {
		pin.X = m.WorldX + (pin.X+180)*scale
		pin.Y = m.WorldY + (90-pin.Y)*scale
	}
	project(&m.Answer)
	for i := range m.Guesses {
		project(&m.Guesses[i])
		m.placeLabel(i)
	}
	return m
}

// Keep the star fixed. For close guesses, search outward for the first
// free spot, preferring the side away from the answer.
func (m *outlineMap) placeLabel(i int) {
	g := &m.Guesses[i]
	start := math.Atan2(g.Y-m.Answer.Y, g.X-m.Answer.X)
	for radius := 0.0; radius <= 180; radius += 24 {
	next:
		for j := range 12 {
			a := start + float64(j)*math.Pi/6
			x, y := g.X+radius*math.Cos(a), g.Y+radius*math.Sin(a)
			if x < 20 || x > 700 || y < 20 || y > 340 || math.Hypot(x-m.Answer.X, y-m.Answer.Y) < 44 {
				continue
			}
			for _, prev := range m.Guesses[:i] {
				if math.Hypot(x-prev.LabelX, y-prev.LabelY) < 40 {
					continue next
				}
			}
			g.LabelX, g.LabelY = x, y
			return
		}
	}
	g.LabelX, g.LabelY = g.X, g.Y
}

func (s *Server) outlinePicture(w http.ResponseWriter, r *http.Request) {
	p, err := s.E.Outline(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.packPicture(w, r, p.Pack, p.Revision, p.File)
}
