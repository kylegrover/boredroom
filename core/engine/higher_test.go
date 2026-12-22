package engine_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

func numberBatch(n int, scale float64) catalog.NoteBatch {
	b := catalog.NoteBatch{Kinds: []catalog.KindSpec{{
		ID: "test/lake", Version: 1,
		Fields: map[string]catalog.FieldSpec{"name": {Type: "string", Key: true, Primary: true}, "size": {Type: "number"}},
		Templates: map[string]catalog.TemplateSpec{"size": {Exercise: "typed", Schedule: "never", Requires: []string{"size"},
			Title: "Size", Answer: "{{size}}", Extra: "Survey, 2020.", Concepts: []catalog.ConceptRef{{ID: "test.size", Weight: 1}}}},
	}}}
	v := scale
	for i := range n {
		b.Notes = append(b.Notes, catalog.NoteIn{Kind: "test/lake", Fields: map[string]any{"name": fmt.Sprintf("lake-%d", i), "size": v}})
		v *= 1.1
	}
	b.Notes = append(b.Notes, catalog.NoteIn{Kind: "test/lake", Fields: map[string]any{"name": "unmeasured"}})
	return b
}

func TestHigherLower(t *testing.T) {
	e := open(t)
	if _, err := e.ApplyBatch("me", "agent:test", numberBatch(80, 10)); err != nil {
		t.Fatal(err)
	}
	if offer, _, _, err := e.HigherReady(); offer != nil || err != nil {
		t.Fatal("offered without the setting", err)
	}
	if _, err := e.StartHigher(); !errors.Is(err, engine.ErrNoHigher) {
		t.Fatal(err)
	}
	if _, err := e.SetConfigValue("me", "games.higher_lower", "test/lake#size"); err != nil {
		t.Fatal(err)
	}
	offer, open, best, err := e.HigherReady()
	if err != nil || offer == nil || offer.Measure != "Size" || offer.Source != "Survey, 2020." || open != nil || best != 0 {
		t.Fatal(offer, open, best, err)
	}
	play := func(right bool) *engine.Higher {
		t.Helper()
		_, h, _, err := e.HigherReady()
		if err != nil || h == nil {
			t.Fatal("nothing open", err)
		}
		guess := "lower"
		if (h.Next().Value > h.Known().Value) == right {
			guess = "higher"
		}
		if err := e.PlayHigher(h.ID, h.Progress.Turn, guess); err != nil {
			t.Fatal(err)
		}
		if err := e.PlayHigher(h.ID, h.Progress.Turn, guess); !errors.Is(err, engine.ErrGameTurn) {
			t.Fatal("same turn twice", err)
		}
		if h, err = e.Higher(h.ID); err != nil {
			t.Fatal(err)
		}
		return h
	}
	id, err := e.StartHigher()
	if err != nil {
		t.Fatal(err)
	}
	h, _ := e.Higher(id)
	if len(h.Items) != 31 {
		t.Fatal(len(h.Items))
	}
	seen := map[string]bool{}
	for i, it := range h.Items {
		if seen[it.Name] || it.Name == "unmeasured" {
			t.Fatal("repeated or unmeasured", it)
		}
		seen[it.Name] = true
		if i > 0 {
			a, b := h.Items[i-1].Value, it.Value
			if r := max(a, b) / min(a, b); r < 1.15 || i < 5 && r < 3 {
				t.Fatal("too close", i, r)
			}
		}
	}
	// New data leaves the open run alone.
	if _, err := e.ApplyBatch("me", "agent:test", numberBatch(80, 7000)); err != nil {
		t.Fatal(err)
	}
	if err := e.PlayHigher(id, id, "same"); !errors.Is(err, engine.ErrGameAction) {
		t.Fatal(err)
	}
	play(true)
	play(false)
	h = play(true)
	if h.Progress.Right != 2 || h.Remaining() != 2 || h.Progress.Streak != 1 || !h.Missed(2) || h.Missed(1) || len(h.Seen()) != 4 {
		t.Fatal(h.Progress)
	}
	play(false)
	if h = play(false); h.Progress.End != "Three misses" {
		t.Fatal(h.Progress)
	}
	if _, open, best, err := e.HigherReady(); err != nil || open != nil || best != 2 {
		t.Fatal(open, best, err)
	}
	if _, err := e.StartHigher(); err != nil {
		t.Fatal(err)
	}
	for h = play(true); h.Progress.End == ""; h = play(true) {
	}
	if h.Progress.Right != 30 || h.Progress.End != "You reached the end" {
		t.Fatal(h.Progress)
	}
	if err := e.Void("me", h.Progress.Turn, "retry"); err == nil {
		t.Fatal("reopened a finished run")
	}
	if _, err := e.AppendEvent("me", &ledger.Event{Verb: engine.HigherTurn, SessionID: h.ID}); err == nil {
		t.Fatal("forged a turn")
	}
	// Numbers for the game are not cards to learn.
	sum, err := e.LearnerSummary()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sum.Subjects {
		if s.ID == "test.size" {
			t.Fatal("game-only numbers counted as cards", s)
		}
	}
}
