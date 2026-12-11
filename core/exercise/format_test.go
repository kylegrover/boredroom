package exercise

import (
	"math/rand/v2"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
)

func TestChooseFormat(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	card := &catalog.Card{Concepts: []catalog.ConceptRef{{ID: "demo.planets.inner"}}}
	tmpl := catalog.TemplateSpec{Exercise: "choice", Formats: []string{"choice", "typed"}}
	for _, c := range []struct {
		prefs map[string][]string
		want  string
	}{
		{nil, "choice"},
		{map[string][]string{"demo.planets": {"typed"}}, "typed"},
		{map[string][]string{"demo": {"typed"}, "demo.planets": {"choice"}}, "choice"}, // longest prefix wins
		{map[string][]string{"demo.planets": {"map", "typed"}}, "typed"},               // map not offered: next
		{map[string][]string{"demo.planets": {"map"}}, "choice"},                       // nothing offered: default
		{map[string][]string{"other": {"typed"}}, "choice"},
		{map[string][]string{"demo.plan": {"typed"}}, "choice"}, // prefixes match whole segments
	} {
		if got := ChooseFormat(c.prefs, card, tmpl, rnd); got != c.want {
			t.Errorf("%v: got %s, want %s", c.prefs, got, c.want)
		}
	}
	seen := map[string]bool{}
	for range 50 {
		seen[ChooseFormat(map[string][]string{"demo": {"mix"}}, card, tmpl, rnd)] = true
	}
	if !seen["choice"] || !seen["typed"] || len(seen) != 2 {
		t.Errorf("mix chose %v", seen)
	}
}
