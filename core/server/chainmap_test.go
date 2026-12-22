package server

import (
	"math"
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
)

// Names on the map never sit on top of each other, even for an enclave.
func TestChainLabels(t *testing.T) {
	v := &engine.ChainView{Lands: map[string]engine.Land{
		"Outer Land":  {Lat: -5, Lon: 5, Box: []float64{0, 0, 10, 10}},
		"Inner":       {Lat: -5, Lon: 5.2, Box: []float64{5, 4.8, 5.4, 5.2}},
		"Neighbour":   {Lat: -5.1, Lon: 6, Box: []float64{5.8, 4.9, 6.2, 5.3}},
		"Farther Off": {Lat: -5, Lon: 14, Box: []float64{10, 0, 18, 10}},
	}}
	c := &engine.Chain{From: "Inner", To: "Farther Off", Progress: engine.ChainProgress{Path: []string{"Inner", "Outer Land", "Neighbour"}}}
	m := mapChain(c, v)
	if len(m.Shapes) != 4 {
		t.Fatal(m.Shapes)
	}
	for i, a := range m.Shapes {
		for _, b := range m.Shapes[:i] {
			wide := float64(len(a.Name)+len(b.Name)) * m.Font * .3
			if math.Abs(a.Y-b.Y) < m.Font && math.Abs(a.X-b.X) < wide {
				t.Errorf("%s covers %s", a.Name, b.Name)
			}
		}
	}
}
