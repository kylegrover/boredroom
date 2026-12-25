package engine_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/session"
)

// teachEngine has 20 words to teach and, optionally, 20 ordinary questions.
func teachEngine(t *testing.T, ordinary bool) *engine.Engine {
	t.Helper()
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	b.Kinds[0].Templates["recall"] = tmpl
	b.Notes = nil
	other := b.Kinds[0]
	other.ID = "helper/plain"
	tmpl.GameDeck, tmpl.Concepts = "", []catalog.ConceptRef{{ID: "demo.plain", Weight: 1}}
	other.Templates = map[string]catalog.TemplateSpec{"recall": tmpl}
	if ordinary {
		b.Kinds = append(b.Kinds, other)
	}
	for i := range 20 {
		id := fmt.Sprintf("word%02d", i)
		b.Notes = append(b.Notes, catalog.NoteIn{Key: id, Kind: "helper/word", Fields: map[string]any{"word": id, "meaning": "Meaning of " + id}})
		if ordinary {
			id = fmt.Sprintf("plain%02d", i)
			b.Notes = append(b.Notes, catalog.NoteIn{Key: id, Kind: "helper/plain", Fields: map[string]any{"word": id, "meaning": "Meaning of " + id}})
		}
	}
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetConfig("me", map[string]any{"session.size": 12.0, "session.learn_first": []any{"demo.colors"}}, false); err != nil {
		t.Fatal(err)
	}
	return e
}

type step struct{ pool, card string }

// teachRound plays a round, missing the first `miss` recalls.
func teachRound(t *testing.T, e *engine.Engine, topic string, miss int) (steps []step) {
	t.Helper()
	s, err := e.StartSessionWith("me", engine.StartOptions{Topic: topic})
	if err != nil {
		t.Fatal(err)
	}
	for {
		c, err := e.Advance("me", s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c == nil {
			return steps
		}
		steps = append(steps, step{c.Pool, c.View.CardID})
		if c.Pool == "learn" && (c.View.Exercise != "fact" || c.View.Answer == "") {
			t.Fatalf("a lesson didn't show its answer: %+v", c.View)
		}
		if c.Pool == "recall" && miss > 0 {
			miss--
			if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: "zzz"}}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		answerRight(t, e, c)
	}
}

// A mixed round teaches, puts other cards between, then asks.
func TestRoundTeaches(t *testing.T) {
	for range 40 {
		e := teachEngine(t, true)
		steps := teachRound(t, e, "", 0)
		met := map[string]int{}
		learned, recalled := 0, 0
		for i, s := range steps {
			switch s.pool {
			case "learn":
				met[s.card] = i
				learned++
			case "recall":
				at, ok := met[s.card]
				if !ok || i-at < 2 {
					t.Fatal("asked too soon or never taught", steps)
				}
				recalled++
			case "new":
				if len(s.card) > 11 && s.card[:11] == "helper:word" {
					t.Fatal("tested cold", steps)
				}
			}
		}
		if len(steps) != 12 || learned != 2 || recalled != 2 || steps[0].pool == "learn" {
			t.Fatal(steps)
		}
	}
}

// Lessons and their recalls give no credit; a later round checks for real.
func TestLessonsAreNotChecks(t *testing.T) {
	e := teachEngine(t, false)
	before := dump(t, e)
	steps := teachRound(t, e, "demo.colors", 1)
	pools := map[string]int{}
	for _, s := range steps {
		pools[s.pool]++
	}
	if pools["learn"] != 4 || pools["recall"] != 5 || len(steps) != 9 {
		t.Fatal(pools, steps)
	}
	after := dump(t, e)
	for _, table := range []string{"d_card_memory", "d_concept", "d_card_skill"} {
		if before[table] != after[table] {
			t.Errorf("a lesson changed %s", table)
		}
	}
	now := e.Now().Add(session.GameCooldown + time.Minute)
	e.Now = func() time.Time { return now }
	taught := map[string]bool{}
	for _, s := range steps {
		taught[s.card] = true
	}
	checked := 0
	for _, s := range teachRound(t, e, "demo.colors", 0) {
		if s.pool == "new" {
			if !taught[s.card] {
				t.Fatal("checked a word never taught", s)
			}
			checked++
		}
	}
	if checked == 0 || dump(t, e)["d_card_memory"] == "" {
		t.Fatal("taught words were never checked")
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
}

// "I know this" on a lesson skips the asking and doesn't teach it again.
func TestKnownLesson(t *testing.T) {
	e := teachEngine(t, false)
	s, err := e.StartSessionWith("me", engine.StartOptions{Topic: "demo.colors"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil || c.Pool != "learn" {
		t.Fatal(c, err)
	}
	known := c.View.CardID
	if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "know"}); err != nil {
		t.Fatal(err)
	}
	for range 8 {
		for _, st := range teachRound(t, e, "demo.colors", 0) {
			if st.card == known {
				t.Fatal("asked straight after seeing the answer, or taught again", st)
			}
		}
	}
}
