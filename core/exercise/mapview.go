package exercise

import (
	"fmt"
	"math"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
)

type bbox struct{ minx, miny, maxx, maxy float64 }

func (b bbox) w() float64 { return b.maxx - b.minx }
func (b bbox) h() float64 { return b.maxy - b.miny }
func (b bbox) intersects(o bbox) bool {
	return b.minx <= o.maxx && o.minx <= b.maxx && b.miny <= o.maxy && o.miny <= b.maxy
}

func noteBBox(n *catalog.Note, field string) (bbox, bool) {
	l, ok := n.Fields[field].([]any)
	if !ok || len(l) != 4 {
		return bbox{}, false
	}
	var v [4]float64
	for i, e := range l {
		f, ok := e.(float64)
		if !ok {
			return bbox{}, false
		}
		v[i] = f
	}
	return bbox{v[0], v[1], v[2], v[3]}, true
}

// frameView grows a frame to a 1.6:1 view and returns it with its x scale.
func frameView(frame bbox, grow, minW, minH float64) (bbox, float64) {
	cx, cy := (frame.minx+frame.maxx)/2, (frame.miny+frame.maxy)/2
	k := math.Max(0.35, math.Cos(-cy*math.Pi/180))
	w := math.Max(frame.w()*grow, minW)
	h := math.Max(frame.h()*grow, minH)
	const aspect = 1.6
	if w*k/h < aspect {
		w = h * aspect / k
	} else {
		h = w * k / aspect
	}
	if h > 150 {
		h = 150
	}
	return bbox{cx - w/2, cy - h/2, cx + w/2, cy + h/2}, k
}

// Correction uses the presentation's exact framing. Strip all answer handles
// and labels; the client needs only the correct and selected shapes.
func (m *MapView) Correction(expected, selected string) *MapView {
	if m == nil {
		return nil
	}
	result := *m
	result.Clickable = false
	result.Shapes = append([]MapShape(nil), m.Shapes...)
	for i := range result.Shapes {
		s := &result.Shapes[i]
		if m.Clickable {
			s.Class = "land"
			if s.Value != "" && s.Value == expected {
				s.Class = "land target"
			} else if s.Value != "" && s.Value == selected {
				s.Class = "land missed"
			}
		}
		s.Title, s.Value = "", ""
	}
	return &result
}

// mapView frames the map: around the target for identify, around the
// target's region for locate. Coordinates are longitude and minus latitude.
func mapView(x ledger.Execer, cat *catalog.Catalog, l *Loaded, p *Presented) (*MapView, error) {
	ms := l.T.Map
	bf := ms.BBox
	if bf == "" {
		bf = "bbox"
	}
	all, err := cat.NotesOfKind(x, l.Note.KindID)
	if err != nil {
		return nil, err
	}
	target, ok := noteBBox(l.Note, bf)
	if !ok {
		return nil, fmt.Errorf("note %s has no %s", l.Note.ID, bf)
	}
	frame := target
	minW, minH := 24.0, 14.0
	grow := 4.0
	if p.Mode == "locate" && ms.Near != "" {
		region := catalog.FieldString(l.Note.Fields[ms.Near])
		for _, n := range all {
			if region != "" && catalog.FieldString(n.Fields[ms.Near]) == region {
				if b, ok := noteBBox(n, bf); ok && b.w() < 120 {
					frame = bbox{math.Min(frame.minx, b.minx), math.Min(frame.miny, b.miny), math.Max(frame.maxx, b.maxx), math.Max(frame.maxy, b.maxy)}
				}
			}
		}
		grow, minW, minH = 1.3, 30, 18
	}
	view, k := frameView(frame, grow, minW, minH)
	w, h := view.w(), view.h()
	mv := &MapView{ScaleX: k, Clickable: p.Mode == "locate"}
	mv.ViewBox = fmt.Sprintf("%.2f %.2f %.2f %.2f", view.minx*k, view.miny, w*k, h)
	dotArea := w * h / 3000
	for _, n := range all {
		b, ok := noteBBox(n, bf)
		if !ok || !b.intersects(view) {
			continue
		}
		s := MapShape{D: catalog.FieldString(n.Fields[ms.Shape]), Class: "land"}
		if ms.Label != "" {
			s.Title = catalog.First(catalog.FieldString(n.Fields[ms.Label]))
		}
		quizzable := true
		for _, r := range l.T.Requires {
			if catalog.FieldString(n.Fields[r]) == "" {
				quizzable = false
			}
		}
		if mv.Clickable && quizzable {
			s.Value = n.ID
			s.Class = "land pick"
		}
		if p.Mode == "identify" && n.ID == l.Note.ID {
			s.Class = "land target"
		}
		if b.w()*b.h() < dotArea && (quizzable || n.ID == l.Note.ID) {
			s.Dot = true
			s.CX, s.CY = (b.minx+b.maxx)/2*k, (b.miny+b.maxy)/2
			s.R = w * k / 110
		}
		mv.Shapes = append(mv.Shapes, s)
	}
	return mv, nil
}
