package engine_test

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/packs"
)

func open(t *testing.T) *engine.Engine {
	t.Helper()
	e, err := engine.Open("", packs.FS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	clock := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { clock = clock.Add(7 * time.Second); return clock }
	e.Rand = rand.New(rand.NewPCG(1, 2))
	return e
}

func installAll(t *testing.T, e *engine.Engine) {
	t.Helper()
	for _, id := range e.Cat.Packs.Builtin() {
		if _, st, err := e.InstallPack(id, "me"); err != nil {
			t.Fatalf("install %s: %v", id, err)
		} else {
			t.Logf("%s: %s", id, st)
		}
	}
}

// answerRight answers the current card correctly where the engine can tell
// what correct is.
func answerRight(t *testing.T, e *engine.Engine, s *engine.Shown) *engine.Outcome {
	t.Helper()
	a := engine.Action{Kind: "answer"}
	p := s.Presented
	switch s.View.Exercise {
	case "choice", "map":
		a.Response = exercise.Response{Value: p.Expect}
	case "typed", "cloze":
		a.Response = exercise.Response{Value: catalog.First(p.Expect)}
	case "reveal":
		a.Response = exercise.Response{Self: 3}
	case "order":
		l, err := exercise.Load(e.DB, e.Cat, s.View.CardID)
		if err != nil {
			t.Fatal(err)
		}
		items, _ := l.Note.Fields[l.T.Items].([]any)
		for _, it := range items {
			a.Response.Values = append(a.Response.Values, it.(string))
		}
	case "read":
		a.Kind = "finish"
	case "fact":
		a.Kind = "ack"
	}
	out, err := e.Respond("me", s.Session.ID, s.View.CardID, a)
	if err != nil {
		t.Fatalf("respond to %s (%s): %v", s.View.CardID, s.View.Exercise, err)
	}
	return out
}

func TestSessionsAcrossAllPacks(t *testing.T) {
	e := open(t)
	installAll(t, e)
	if _, err := e.SetConfig("me", map[string]any{"session.new_per_day": 1000.0, "session.daily_due_target": 5000.0}, false); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for i := 0; i < 60; i++ {
		s, err := e.StartSession("me", false, "test")
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for {
			c, err := e.Current("me", s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c == nil {
				break
			}
			n++
			seen[c.View.Exercise]++
			out := answerRight(t, e, c)
			if !out.Resolved {
				t.Fatalf("%s not resolved", c.View.CardID)
			}
			if out.Result != nil && out.Result.Correct != nil && !*out.Result.Correct {
				t.Errorf("%s (%s): right answer graded wrong: %+v", c.View.CardID, c.View.Exercise, out.Result)
			}
		}
		if n == 0 {
			t.Fatalf("session %d showed nothing", i)
		}
		if n > 5 {
			t.Fatalf("session showed %d cards, want at most 5", n)
		}
	}
	t.Logf("exercises seen: %v", seen)
	for _, ex := range []string{"choice", "typed", "map", "reveal", "cloze", "order", "read", "fact"} {
		if seen[ex] == 0 {
			t.Errorf("never saw a %s card", ex)
		}
	}
	sum, err := e.LearnerSummary()
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Subjects) < 5 {
		t.Errorf("summary has %d subjects", len(sum.Subjects))
	}
	for _, s := range sum.Subjects {
		t.Logf("%s %q cards=%d seen=%d ability=%.2f interest=%.2f", s.ID, s.Title, s.Cards, s.Seen, s.Ability, s.Interest)
	}
}

func TestRebuildMatchesIncremental(t *testing.T) {
	e := open(t)
	installAll(t, e)
	for i := 0; i < 4; i++ {
		s, _ := e.StartSession("me", false, "test")
		for {
			c, err := e.Current("me", s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c == nil {
				break
			}
			if i%2 == 0 {
				answerRight(t, e, c)
			} else if _, err := e.Respond("me", s.ID, c.View.CardID, engine.Action{Kind: "skip"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := e.Steer("me", "geo.flags", "less"); err != nil {
		t.Fatal(err)
	}
	before := dump(t, e)
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	after := dump(t, e)
	for tbl, b := range before {
		if after[tbl] != b {
			t.Errorf("%s differs after rebuild", tbl)
		}
	}
}

func dump(t *testing.T, e *engine.Engine) map[string]string {
	t.Helper()
	out := map[string]string{}
	for tbl, q := range map[string]string{
		"card":          `SELECT id, status, schedule FROM card ORDER BY id`,
		"card_concept":  `SELECT card_id, concept_id, weight FROM card_concept ORDER BY 1,2`,
		"d_card_memory": `SELECT card_id, due, round(stability,6), state, reps FROM d_card_memory ORDER BY 1`,
		"d_concept":     `SELECT concept_id, round(ability,6), attempts FROM d_concept_skill ORDER BY 1`,
		"d_interest":    `SELECT concept_id, base, delta, off FROM d_interest ORDER BY 1`,
		"d_session":     `SELECT session_id, shown, answered, correct, skipped FROM d_session ORDER BY 1`,
	} {
		rows, err := e.DB.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		s := ""
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows.Scan(ptrs...)
			for _, v := range vals {
				s += toS(v) + "|"
			}
			s += "\n"
		}
		rows.Close()
		out[tbl] = s
	}
	return out
}

func toS(v any) string {
	switch x := v.(type) {
	case nil:
		return "nil"
	case []byte:
		return string(x)
	default:
		return fmtAny(x)
	}
}

func TestNewCardsCappedPerDay(t *testing.T) {
	e := open(t)
	installAll(t, e)
	if _, err := e.SetConfig("me", map[string]any{"session.new_per_day": 3.0}, false); err != nil {
		t.Fatal(err)
	}
	newCards := map[string]bool{}
	for i := 0; i < 6; i++ {
		s, err := e.StartSession("me", false, "test")
		if err != nil {
			t.Fatal(err)
		}
		for {
			c, err := e.Current("me", s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c == nil {
				break
			}
			if c.Pool == "new" {
				newCards[c.View.CardID] = true
			}
			answerRight(t, e, c)
		}
	}
	if len(newCards) == 0 || len(newCards) > 3 {
		t.Errorf("introduced %d new cards in one day, want 1 to 3", len(newCards))
	}
}

func TestVoidRebuildsModel(t *testing.T) {
	e := open(t)
	installAll(t, e)
	s, _ := e.StartSession("me", false, "test")
	c, err := e.Current("me", s.ID)
	if err != nil || c == nil {
		t.Fatal("no card", err)
	}
	answerRight(t, e, c)
	before, _ := e.LearnerSummary()
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered})
	if err != nil || len(evs) == 0 {
		t.Fatalf("no answered event: %v", err)
	}
	if err := e.Void("me", evs[0].ID, "test"); err != nil {
		t.Fatal(err)
	}
	after, _ := e.LearnerSummary()
	if after.AnsweredDay != before.AnsweredDay-1 {
		t.Errorf("answered today %d -> %d after a void", before.AnsweredDay, after.AnsweredDay)
	}
}
