package engine_test

import (
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/session"
)

// A learn-first topic never tests a card cold: Learn a batch introduces it,
// and a regular round checks it after the cooldown, in either direction.
func TestLearnFirst(t *testing.T) {
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	b.Kinds[0].Templates["recall"] = tmpl
	tmpl.Prompt, tmpl.Answer, tmpl.GameDeck = tmpl.Answer, tmpl.Prompt, "Meanings"
	b.Kinds[0].Templates["reverse"] = tmpl
	// Self-graded, so a round can't teach it: only Learn a batch does.
	for name, x := range b.Kinds[0].Templates {
		x.Exercise = "reveal"
		b.Kinds[0].Templates[name] = x
	}
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	next := func(topic string) string {
		t.Helper()
		s, err := e.StartSessionWith("me", engine.StartOptions{Topic: topic})
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Advance("me", s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c == nil {
			return ""
		}
		return c.View.CardID
	}
	if d, err := e.LearnNext(""); err != nil || d != nil {
		t.Fatal("offered a lesson with no topics set", d, err)
	}
	if _, err := e.SetConfig("me", map[string]any{"session.learn_first": []any{"demo.colors"}}, false); err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{"", "demo.colors"} {
		if id := next(topic); id != "" {
			t.Fatalf("tested %s cold (topic %q)", id, topic)
		}
	}
	if d, err := e.LearnNext("elsewhere"); err != nil || d != nil {
		t.Fatal("offered a lesson outside the topic", d, err)
	}
	d, err := e.LearnNext("demo")
	if err != nil || d == nil || d.Count != 1 {
		t.Fatal(d, err)
	}
	if _, err := e.StartGame(d.ID, "batch"); err != nil {
		t.Fatal(err)
	}
	if d, err := e.LearnNext(""); err != nil || d != nil {
		t.Fatal("offered a word already met", d, err)
	}
	if id := next(""); id != "" {
		t.Fatal("checked straight after the lesson", id)
	}
	now := e.Now().Add(session.GameCooldown + time.Minute)
	e.Now = func() time.Time { return now }
	if id := next(""); id == "" {
		t.Fatal("the word never came back for a check")
	}
}

// Learn a batch deals words not met yet before ones already met.
func TestBatchPrefersUnmet(t *testing.T) {
	e := gameEngine(t)
	if _, err := e.StartGame(testDeck, "batch"); err != nil {
		t.Fatal(err)
	}
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	b.Kinds[0].Templates["recall"] = tmpl
	for _, w := range []string{"red", "green", "pink", "gold", "gray"} {
		b.Notes = append(b.Notes, catalog.NoteIn{Key: w, Kind: "helper/word", Fields: map[string]any{"word": w, "meaning": "The color " + w}})
	}
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	id, err := e.StartGame(testDeck, "batch")
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Game(id)
	if err != nil || len(g.Items) != 5 {
		t.Fatal(g, err)
	}
	for _, it := range g.Items {
		if it.Card == "helper:one#recall" {
			t.Fatal("dealt a met word ahead of new ones")
		}
	}
}

// The order of session.learn_first decides which deck is offered.
func TestLearnNextOrder(t *testing.T) {
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	b.Kinds[0].Templates["recall"] = tmpl
	tmpl.GameDeck, tmpl.Concepts = "Shades", []catalog.ConceptRef{{ID: "demo.shades", Weight: 1}}
	b.Kinds[0].Templates["shade"] = tmpl
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	for _, order := range [][]any{{"demo.colors", "demo.shades"}, {"demo.shades", "demo.colors"}} {
		if _, err := e.SetConfig("me", map[string]any{"session.learn_first": order}, false); err != nil {
			t.Fatal(err)
		}
		want := map[any]string{"demo.colors": "Colors", "demo.shades": "Shades"}[order[0]]
		if d, err := e.LearnNext(""); err != nil || d == nil || d.Title != want {
			t.Fatalf("want %s first, got %+v %v", want, d, err)
		}
	}
}
