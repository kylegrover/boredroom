package engine_test

import (
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/session"
)

func TestDiscoveryRounds(t *testing.T) {
	e := open(t)
	b := wordBatch()
	b.Concepts = []catalog.Concept{{ID: "demo.colors", Title: "First colors", Kind: "discovery"}}
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.Schedule = "once"
	b.Kinds[0].Templates["recall"] = tmpl
	for _, word := range []string{"red", "green"} {
		b.Notes = append(b.Notes, catalog.NoteIn{Key: word, Kind: "helper/word", Fields: map[string]any{"word": word, "meaning": "Find " + word}})
	}
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	for _, round := range []struct {
		topic string
		want  int
	}{{"", 1}, {"demo.colors", 2}} {
		s, err := e.StartSessionWith("me", engine.StartOptions{Topic: round.topic})
		if err != nil {
			t.Fatal(err)
		}
		if round.topic != "" && s.Size != round.want {
			t.Fatal(s.Size)
		}
		for n := 0; n <= round.want; n++ {
			c, err := e.Advance("me", s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if n == round.want {
				if c != nil {
					t.Fatal("too many questions")
				}
				break
			}
			if c == nil {
				t.Fatalf("%q ended at %d, want %d", round.topic, n, round.want)
			}
			if round.topic == "" {
				if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "reveal"}); err != nil {
					t.Fatal(err)
				}
				now := e.Now().Add(24 * time.Hour)
				e.Now = func() time.Time { return now }
			} else {
				answerRight(t, e, c)
			}
		}
	}
	sets, err := session.Discoveries(e.DB)
	if err != nil || len(sets) != 1 || sets[0].Done != 3 || sets[0].Total != 3 || sets[0].Revealed != 1 {
		t.Fatal(sets, err)
	}
}
