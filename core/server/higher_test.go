package server_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
)

func TestHigherPage(t *testing.T) {
	e, ts := setup(t)
	b := catalog.NoteBatch{Kinds: []catalog.KindSpec{{
		ID: "test/lake", Version: 1,
		Fields: map[string]catalog.FieldSpec{"name": {Type: "string", Key: true, Primary: true}, "size": {Type: "number"}},
		Templates: map[string]catalog.TemplateSpec{"size": {Exercise: "typed", Schedule: "never", Title: "Lake size, 2020",
			Answer: "{{size}}", Extra: "A made-up survey.", Concepts: []catalog.ConceptRef{{ID: "test.size", Weight: 1}}}},
	}}}
	for i, v := range []float64{12, 340, 5600, 78000, 9100000, 2340000000} {
		b.Notes = append(b.Notes, catalog.NoteIn{Kind: "test/lake", Fields: map[string]any{"name": fmt.Sprintf("Lake-%d", i), "size": v}})
	}
	if _, err := e.ApplyBatch("me", "agent:test", b); err != nil {
		t.Fatal(err)
	}
	if _, page, _ := get(t, ts, "/games"); strings.Contains(page, "Higher or lower") {
		t.Fatal("offered without the setting")
	}
	if post(t, ts, "/higher", nil).Header.Get("Location") != "/games" {
		t.Fatal("started without the setting")
	}
	if _, err := e.SetConfigValue("me", "games.higher_lower", "test/lake#size"); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	for _, path := range []string{"/", "/games"} {
		if _, page, _ := get(t, ts, path); !strings.Contains(page, `action="/higher"`) || !strings.Contains(page, "Lake size, 2020") {
			t.Fatal("no launcher on", path)
		}
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("browsing started a game")
	}
	path := post(t, ts, "/higher", nil).Header.Get("Location")
	id := strings.TrimPrefix(path, "/higher/")
	for {
		h, err := e.Higher(id)
		if err != nil {
			t.Fatal(err)
		}
		code, page, _ := get(t, ts, path)
		if code != 200 || !strings.Contains(page, "A made-up survey.") {
			t.Fatal(code)
		}
		if h.Progress.End != "" {
			if !strings.Contains(page, "Play again") || h.Progress.Right != 5 || !strings.Contains(page, "2.34 billion") || !strings.Contains(page, "78,000") {
				t.Fatal("results", h.Progress)
			}
			break
		}
		for _, later := range h.Items[h.Progress.At+2:] {
			if strings.Contains(page, later.Name) {
				t.Fatal("page gives away what comes later")
			}
		}
		guess := "lower"
		if h.Next().Value > h.Known().Value {
			guess = "higher"
		}
		post(t, ts, path, url.Values{"turn": {h.Progress.Turn}, "guess": {guess}})
	}
	if code, _, _ := get(t, ts, "/higher/nope"); code != 404 {
		t.Fatal(code)
	}
}
