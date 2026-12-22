package server_test

import (
	"strings"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
)

func TestWorldMap(t *testing.T) {
	e, ts := setup(t)
	b := boardBatch()
	b.Kinds = append(b.Kinds, catalog.KindSpec{ID: "test/motto", Version: 1,
		Fields: map[string]catalog.FieldSpec{"land": {Type: "string", Primary: true}, "key": {Type: "string", Key: true}, "motto": {Type: "string"}},
		Templates: map[string]catalog.TemplateSpec{"motto": {Exercise: "typed", Prompt: "{{land}}", Answer: "{{motto}}",
			Concepts: []catalog.ConceptRef{{ID: "test.motto", Weight: 1}}}}})
	for key, land := range map[string]string{"ma": "Arland", "mb": "Bovaria", "mx": "Nowhere"} {
		b.Notes = append(b.Notes, catalog.NoteIn{Kind: "test/motto", Fields: map[string]any{"key": key, "land": land, "motto": "onward"}})
	}
	if _, err := e.ApplyBatch("me", "agent:test", b); err != nil {
		t.Fatal(err)
	}
	state := func(name, layer string) string {
		t.Helper()
		w, err := e.World()
		if err != nil || w == nil {
			t.Fatal(w, err)
		}
		for _, p := range w.Places {
			if p.Name == name {
				return p.States[layer]
			}
		}
		t.Fatal("no place", name)
		return ""
	}
	want := func(name, layer, s string) {
		t.Helper()
		if got := state(name, layer); got != s {
			t.Fatalf("%s in %s: %q, want %q", name, layer, got, s)
		}
	}
	want("Arland", "test.motto", engine.WorldNew)
	want("Zed", "test.motto", "") // no card is not the same as untried

	// Giving up a map game leaves untouched places untried, not wrong.
	w, _ := e.World()
	ids := map[string]string{}
	for _, p := range w.Places {
		ids[p.Name] = p.ID
	}
	if _, err := e.FinishBoard("me", engine.BoardRun{Run: ledger.NewID(), Board: "inner-sea", Mode: engine.BoardName, GaveUp: true,
		Places: []string{ids["Arland"], ids["Bovaria"], ids["Côte Caldera"]}, Turns: []engine.BoardTurn{{Do: "name", Place: ids["Arland"]}}}); err != nil {
		t.Fatal(err)
	}
	place := w.Layers[0].ID
	want("Arland", place, engine.WorldMet)
	want("Bovaria", place, engine.WorldNew)
	// Games saved before "got" existed say the same thing.
	old := &ledger.Event{Verb: engine.BoardFinished}
	old.SetData(map[string]any{"board": "far-reaches", "found": 1, "total": 2, "missed": []string{ids["Yon"]}})
	if _, err := e.AppendEvent("me", old); err == nil {
		t.Fatal("a client forged a map game")
	}
	old.Actor, old.TS = "me", e.Now().UnixMilli()
	if err := ledger.Append(e.DB, old); err != nil {
		t.Fatal(err)
	}
	want("Zed", place, engine.WorldMet)
	want("Yon", place, engine.WorldNew)

	answer := func(topic, value string) string {
		t.Helper()
		s, err := e.StartSessionWith("me", engine.StartOptions{ReplaceOpen: true, Extra: true, Topic: topic})
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Advance("me", s.ID)
		if err != nil || c == nil {
			t.Fatal(c, err)
		}
		if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: value}}); err != nil {
			t.Fatal(err)
		}
		n, err := e.Cat.Card(e.DB, c.View.CardID)
		if err != nil {
			t.Fatal(err)
		}
		note, err := e.Cat.Note(e.DB, n.NoteID)
		if err != nil {
			t.Fatal(err)
		}
		return catalog.FieldString(note.Fields["land"])
	}
	seen := map[string]string{answer("test.motto", "onward"): engine.WorldRight}
	seen[answer("test.motto", "backward")] = engine.WorldMissed
	seen[answer("test.motto", "onward")] = engine.WorldRight
	for name, s := range seen {
		if name != "Nowhere" {
			want(name, "test.motto", s)
		}
	}
	now := e.Now().AddDate(1, 0, 0)
	e.Now = func() time.Time { return now }
	for name, s := range seen {
		if name != "Nowhere" && s == engine.WorldRight {
			want(name, "test.motto", engine.WorldDue)
		}
	}

	before, _ := ledger.LastID(e.DB)
	code, page, _ := get(t, ts, "/world?layer=test.motto")
	if code != 200 || !strings.Contains(page, `data-layer="test.motto"`) || !strings.Contains(page, "Not tried yet") || strings.Contains(page, "ZgotmplZ") {
		t.Fatal("page", code)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("looking at the map wrote history")
	}
	if _, page, _ := get(t, ts, "/me"); !strings.Contains(page, `href="/world"`) {
		t.Fatal("no link from Progress")
	}
}
