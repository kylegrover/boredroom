package server

import (
	"encoding/json"
	"errors"
	"html/template"
	"net/http"

	"github.com/kylegrover/boredroom/core/engine"
)

var worldLabels = map[string]string{
	engine.WorldRight:  "Right last time",
	engine.WorldDue:    "Right, due again",
	engine.WorldMissed: "Missed last time",
	engine.WorldMet:    "Met, not checked",
	engine.WorldNew:    "Not tried yet",
}

type worldState struct{ ID, Label string }

type worldPage struct {
	*engine.World
	Layer  engine.WorldLayer
	States []worldState
	Data   template.JS // every layer, so switching needs no reload
}

func (s *Server) handleWorld(w http.ResponseWriter, r *http.Request) error {
	m, err := s.E.World()
	if err != nil {
		return err
	}
	if m == nil || len(m.Layers) == 0 {
		http.Redirect(w, r, "/maps", http.StatusSeeOther)
		return nil
	}
	p := &worldPage{World: m, Layer: m.Layers[0]}
	for _, l := range m.Layers {
		if l.ID == r.URL.Query().Get("layer") {
			p.Layer = l
		}
	}
	for _, id := range engine.WorldStates {
		p.States = append(p.States, worldState{id, worldLabels[id]})
	}
	places := map[string]any{}
	for _, x := range m.Places {
		places[x.ID] = map[string]any{"name": x.Name, "states": x.States}
	}
	b, err := json.Marshal(map[string]any{"places": places, "layers": m.Layers, "labels": worldLabels})
	if err != nil {
		return err
	}
	p.Data = template.JS(b)
	d := s.base("world")
	d.World = p
	return s.render(w, "layout", d)
}

type placePage struct{ *engine.PlacePage }

func (p *placePage) Label(layer string) string { return worldLabels[p.Place.States[layer]] }

func (s *Server) handlePlace(w http.ResponseWriter, r *http.Request) error {
	p, err := s.E.PlacePage(r.PathValue("id"))
	if errors.Is(err, engine.ErrNoPlace) {
		http.NotFound(w, r)
		return nil
	}
	if err != nil {
		return err
	}
	d := s.base("place")
	d.Place = &placePage{p}
	return s.render(w, "layout", d)
}
