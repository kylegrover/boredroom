package server

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"

	"github.com/kylegrover/boredroom/core/engine"
)

type chainPage struct {
	Run    *engine.Chain
	View   *engine.ChainView
	Map    *chainMap
	Missed []string // names already tried from the current country
}

// chainLauncher feeds the Games panel: a new run, or the one left open.
type chainLauncher struct{ Open *engine.Chain }

func (s *Server) chainLauncher() (*chainLauncher, error) {
	ok, open, err := s.E.ChainReady()
	if err != nil || !ok {
		return nil, err
	}
	return &chainLauncher{open}, nil
}

func (s *Server) startChain(w http.ResponseWriter, r *http.Request) error {
	id, err := s.E.StartChain()
	if errors.Is(err, engine.ErrNoChain) {
		http.Redirect(w, r, "/games", http.StatusSeeOther)
		return nil
	}
	if err != nil {
		return err
	}
	http.Redirect(w, r, "/chain/"+id, http.StatusSeeOther)
	return nil
}

func (s *Server) chainPage(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		if err := r.ParseForm(); err != nil {
			return userError{engine.ErrGameAction}
		}
		f := r.PostForm
		err := s.E.PlayChain(id, f.Get("turn"), f.Get("action"), f.Get("guess"))
		next := "/chain/" + id
		switch {
		case errors.Is(err, engine.ErrNoChain):
			http.NotFound(w, r)
			return nil
		case errors.Is(err, engine.ErrUnknownPlace):
			next += "?notice=place"
		case errors.Is(err, engine.ErrRepeatedGuess):
			next += "?notice=repeat"
		case err != nil && !errors.Is(err, engine.ErrGameTurn) && !errors.Is(err, engine.ErrGameAction):
			return err
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return nil
	}
	c, err := s.E.Chain(id)
	if errors.Is(err, engine.ErrNoChain) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		return err
	}
	v, err := s.E.ChainView(c)
	if err != nil {
		return err
	}
	d := s.base("chain")
	d.Chain = &chainPage{Run: c, View: v, Map: mapChain(c, v)}
	for _, m := range c.Progress.Misses {
		if m.At == c.Current() {
			d.Chain.Missed = append(d.Chain.Missed, m.Guess)
		}
	}
	p := c.Progress
	switch r.URL.Query().Get("notice") {
	case "place":
		d.Notice = "Pick a country from the suggestions. No try used."
	case "repeat":
		d.Notice = "You've already named that one. No try used."
	default:
		switch {
		case p.End != "" || p.Turn == c.ID:
		case p.Action == "guess" && p.Hit:
			d.Notice = fmt.Sprintf("Yes, on to %s.", c.Current())
		case p.Action == "guess":
			d.Notice = fmt.Sprintf("%s doesn't border %s.", p.Guess, c.Current())
		case p.Action == "hint":
			d.Notice = fmt.Sprintf("Hint: go through %s.", p.Guess)
		case p.Action == "back":
			d.Notice = fmt.Sprintf("Back in %s.", c.Current())
		}
	}
	return s.render(w, "layout", d)
}

type chainShape struct {
	Name, Class, Path string
	X, Y              float64 // label
	Label             bool
}

type chainMap struct {
	Box         string
	Squash      float64 // longitude scale at the middle latitude
	Font, Pixel float64
	Shapes      []chainShape
}

// mapChain draws only countries that have been named, so an unfinished map
// never shows where to go next.
func mapChain(c *engine.Chain, v *engine.ChainView) *chainMap {
	type item struct{ name, class string }
	var items []item
	add := func(name, class string) {
		if !slices.ContainsFunc(items, func(i item) bool { return i.name == name }) {
			items = append(items, item{name, class})
		}
	}
	add(c.From, "end")
	add(c.To, "end")
	for _, n := range c.Progress.Path {
		add(n, "path")
	}
	if !c.Solved() {
		for _, n := range v.Route {
			add(n, "route")
		}
	}
	for _, m := range c.Progress.Misses {
		add(m.Guess, "miss")
	}
	left, top, right, bottom := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, i := range items {
		b := v.Lands[i.name].Box
		left, top, right, bottom = min(left, b[0]), min(top, b[1]), max(right, b[2]), max(bottom, b[3])
	}
	m := &chainMap{Squash: max(.35, math.Cos((top+bottom)/2*math.Pi/180))}
	left, right = left*m.Squash, right*m.Squash
	// Pad to a 3:2 frame so the page keeps its shape between turns.
	w, h := (right-left)*1.14, (bottom-top)*1.14
	w, h = max(w, h*1.5), max(h, w/1.5)
	x, y := (left+right-w)/2, (top+bottom-h)/2
	m.Box = fmt.Sprintf("%.2f %.2f %.2f %.2f", x, y, w, h)
	m.Font, m.Pixel = w/24, w/600
	for _, i := range items {
		land := v.Lands[i.name]
		class := i.class
		if i.name == c.Current() && c.Progress.End == "" {
			class += " now"
		}
		m.Shapes = append(m.Shapes, chainShape{Name: i.name, Class: class, Path: land.Shape,
			X: land.Lon * m.Squash, Y: -land.Lat, Label: i.class != "miss"})
	}
	m.placeLabels(v, y, y+h)
	slices.Reverse(m.Shapes) // the two ends are drawn last, on top
	return m
}

// placeLabels sets a small country's name beside it rather than over it,
// then moves any name that would cover another to the nearest free line.
func (m *chainMap) placeLabels(v *engine.ChainView, top, bottom float64) {
	line := m.Font * 1.15
	var placed []*chainShape
	free := func(s *chainShape, y float64) bool {
		if y < top+line/2 || y > bottom-line/2 {
			return false
		}
		for _, p := range placed {
			wide := float64(len([]rune(s.Name))+len([]rune(p.Name))) * m.Font * .3
			if math.Abs(p.Y-y) < line && math.Abs(p.X-s.X) < wide {
				return false
			}
		}
		return true
	}
	for i := range m.Shapes {
		s := &m.Shapes[i]
		if !s.Label {
			continue
		}
		want := s.Y
		if b := v.Lands[s.Name].Box; b[3]-b[1] < 2*line {
			want = b[1] - line*.6
		}
		for n := range 24 {
			// 0, +1, -1, +2, -2 … half lines away
			y := want + float64((n+1)/2)*line/2*float64(1-2*((n+1)%2))
			if free(s, y) {
				want = y
				break
			}
		}
		s.Y = want
		placed = append(placed, s)
	}
}
