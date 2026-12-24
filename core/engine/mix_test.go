package engine_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
)

// mixEngine has 40 words, the first `reviewed` of them answered and overdue.
func mixEngine(t *testing.T, reviewed int, settings map[string]any) *engine.Engine {
	t.Helper()
	e := open(t)
	b := wordBatch()
	b.Notes = nil
	for i := range 40 {
		id := fmt.Sprintf("word%02d", i)
		b.Notes = append(b.Notes, catalog.NoteIn{Key: id, Kind: "helper/word", Fields: map[string]any{"word": id, "meaning": "Meaning of " + id}})
	}
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	set := map[string]any{"session.size": float64(max(reviewed, 1)), "session.new_per_day": 1000.0, "session.daily_due_target": 1000.0}
	if _, err := e.SetConfig("me", set, false); err != nil {
		t.Fatal(err)
	}
	if reviewed > 0 {
		playMix(t, e, "")
	}
	now := e.Now().Add(60 * 24 * time.Hour)
	e.Now = func() time.Time { return now }
	if _, err := e.SetConfig("me", settings, false); err != nil {
		t.Fatal(err)
	}
	return e
}

func playMix(t *testing.T, e *engine.Engine, topic string) (pools []string) {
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
			return pools
		}
		pools = append(pools, c.Pool)
		answerRight(t, e, c)
	}
}

func count(pools []string) map[string]int {
	n := map[string]int{}
	for _, p := range pools {
		n[p]++
	}
	return n
}

// A review backlog shares a mixed round with new cards instead of filling it.
func TestMixedRoundSharesBacklog(t *testing.T) {
	e := mixEngine(t, 20, map[string]any{"session.size": 12.0, "session.new_per_day": 25.0, "session.daily_due_target": 5.0})
	got := playMix(t, e, "")
	if n := count(got); len(got) != 12 || n["due"] != 6 || n["new"] != 6 || got[0] != "due" || got[1] != "new" {
		t.Fatal(got)
	}
	// A round on one topic still clears its reviews first.
	if n := count(playMix(t, e, "demo.colors")); n["due"] != 12 {
		t.Fatal(n)
	}
}

// The daily cap on new cards holds, and practice fills what is left.
func TestMixedRoundFills(t *testing.T) {
	e := mixEngine(t, 20, map[string]any{"session.size": 12.0, "session.new_per_day": 3.0, "session.daily_due_target": 5.0})
	if n := count(playMix(t, e, "")); n["due"] != 9 || n["new"] != 3 {
		t.Fatal(n)
	}
	if n := count(playMix(t, e, "")); n["due"] != 11 || n["new"] != 0 || n["early"] != 0 {
		t.Fatal(n)
	}
	// Everything was reviewed moments ago: nothing is worth repeating yet.
	if got := playMix(t, e, ""); len(got) != 0 {
		t.Fatal("repeated cards straight away", got)
	}
	now := e.Now().Add(24 * time.Hour)
	e.Now = func() time.Time { return now }
	n := count(playMix(t, e, ""))
	if n["early"]+n["due"]+n["new"] != 12 || n["early"] == 0 || n["new"] != 3 {
		t.Fatal(n)
	}
}
