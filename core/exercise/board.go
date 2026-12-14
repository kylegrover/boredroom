package exercise

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/kylegrover/boredroom/core/catalog"
)

// BoardPlace is one place to name on a board, with the label position on the
// board's map and every name that counts for it.
type BoardPlace struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Accept []string `json:"accept"`
	X      float64  `json:"x"`
	Y      float64  `json:"y"`
}

// BoardMap is a whole region drawn for a naming game: every place in it is
// marked, nothing is clickable, and neighbours outside it are context.
type BoardMap struct {
	*MapView
	FontSize float64 `json:"font_size"`
}

// Board frames every note of a locate template that shares region in its
// near field. all is every note of the kind; a note counts only when it has
// the template's required fields. A kind with an "aliases" field adds those
// names. It returns nil when the region has no places.
func Board(all []*catalog.Note, t catalog.TemplateSpec, regions ...string) (*BoardMap, []BoardPlace) {
	ms := t.Map
	if ms == nil || ms.Mode != "locate" || ms.Near == "" || len(regions) == 0 {
		return nil, nil
	}
	bf := ms.BBox
	if bf == "" {
		bf = "bbox"
	}
	in := func(n *catalog.Note) bool {
		if region := catalog.FieldString(n.Fields[ms.Near]); region == "" || !slices.Contains(regions, region) {
			return false
		}
		for _, r := range t.Requires {
			if catalog.FieldString(n.Fields[r]) == "" {
				return false
			}
		}
		return true
	}
	var frame bbox
	found := false
	for _, n := range all {
		if b, ok := noteBBox(n, bf); ok && in(n) && b.w() < 120 {
			if !found {
				frame, found = b, true
			} else {
				frame = bbox{math.Min(frame.minx, b.minx), math.Min(frame.miny, b.miny), math.Max(frame.maxx, b.maxx), math.Max(frame.maxy, b.maxy)}
			}
		}
	}
	if !found {
		return nil, nil
	}
	view, k := frameView(frame, 1.08, 12, 8)
	w, h := view.w(), view.h()
	mv := &MapView{ScaleX: k}
	mv.ViewBox = fmt.Sprintf("%.2f %.2f %.2f %.2f", view.minx*k, view.miny, w*k, h)
	dotArea := w * h / 950
	var places []BoardPlace
	for _, n := range all {
		b, ok := noteBBox(n, bf)
		if !ok || !b.intersects(view) {
			continue
		}
		s := MapShape{D: catalog.FieldString(n.Fields[ms.Shape]), Class: "land"}
		if in(n) {
			label := catalog.FieldString(n.Fields[ms.Label])
			p := BoardPlace{ID: n.ID, Name: catalog.First(label), X: (b.minx + b.maxx) / 2 * k, Y: (b.miny + b.maxy) / 2}
			p.Accept = append(catalog.Alternatives(label), catalog.Alternatives(catalog.FieldString(n.Fields["aliases"]))...)
			if p.Name == "" {
				continue
			}
			places = append(places, p)
			s.Value, s.Class = n.ID, "land place"
			// A small archipelago can span plenty of water while its individual
			// islands are almost invisible. Use a more generous threshold there.
			area := b.w() * b.h()
			if area < dotArea || (strings.Count(s.D, "M") >= 3 && area < w*h/120) {
				s.Dot = true
				s.CX, s.CY, s.R = p.X, p.Y, w*k/135
			}
		}
		mv.Shapes = append(mv.Shapes, s)
	}
	return &BoardMap{MapView: mv, FontSize: w * k / 55}, places
}
