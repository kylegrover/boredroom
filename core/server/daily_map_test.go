package server

import (
	"math"
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
)

func TestOutlinePins(t *testing.T) {
	p := &engine.Outline{Target: &engine.OutlinePoint{Name: "Target", Lon: 179}}
	p.Progress.Fixes = []engine.OutlineFix{{OutlinePoint: engine.OutlinePoint{Lon: -179}}}
	m := mapOutline(p)
	if d := m.Guesses[0].X - m.Answer.X; d <= 0 || d > 25 {
		t.Fatal("date line separated nearby guesses", d)
	}
	// A distant guess compresses the five nearby ones against the star.
	for _, lon := range []float64{178, 177, 176, 175, 20} {
		p.Progress.Fixes = append(p.Progress.Fixes, engine.OutlineFix{OutlinePoint: engine.OutlinePoint{Lon: lon}})
	}
	m = mapOutline(p)
	for i, g := range m.Guesses {
		if g.LabelX < 20 || g.LabelX > 700 || g.LabelY < 20 || g.LabelY > 340 || math.Hypot(g.LabelX-m.Answer.X, g.LabelY-m.Answer.Y) < 42 {
			t.Fatal("clipped number or covered star", g)
		}
		for _, prev := range m.Guesses[:i] {
			if math.Hypot(g.LabelX-prev.LabelX, g.LabelY-prev.LabelY) < 38 {
				t.Fatal("overlapping numbers", g, prev)
			}
		}
	}
}
