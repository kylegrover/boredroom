package engine_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/session"
)

// A hint shown beside a typed question is help, so the answer is practice.
// The cue inside a gap, such as the verb to conjugate, is part of the
// question: the answer is an independent check, right or wrong.
func TestPromptAssistance(t *testing.T) {
	for _, tc := range []struct{ format, value, kind, assistance string }{
		{"typed", "blue", "practice", "hint"},
		{"cloze", "blue", "independent", "none"},
		{"cloze", "wrong", "independent", "none"},
	} {
		t.Run(tc.format+" "+tc.value, func(t *testing.T) {
			e := open(t)
			b := wordBatch()
			tmpl := b.Kinds[0].Templates["recall"]
			tmpl.Exercise = tc.format
			if tc.format == "typed" {
				tmpl.Hint = "Starts with b"
			} else {
				tmpl.Text = "The sky is [[blue::a color]]"
			}
			b.Kinds[0].Templates["recall"] = tmpl
			if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
				t.Fatal(err)
			}
			s, err := e.StartSession("me", true, "test")
			if err != nil {
				t.Fatal(err)
			}
			c, err := e.Advance("me", s.ID)
			if err != nil || c == nil {
				t.Fatalf("advance: %v", err)
			}
			if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: tc.value}}); err != nil {
				t.Fatal(err)
			}
			ev := onlyEvent(t, e, ledger.Answered)
			var data struct {
				Evidence struct{ Assistance, Kind string }
			}
			if err := ev.DataInto(&data); err != nil || data.Evidence.Kind != tc.kind || data.Evidence.Assistance != tc.assistance {
				t.Fatalf("got %+v %v", data, err)
			}
			counted := tc.kind == "independent"
			if d := dump(t, e); (d["d_card_memory"] != "") != counted || (d["d_concept"] != "") != counted {
				t.Fatal("memory or skill disagrees with the evidence")
			}
		})
	}
}

func TestBacklogDoesNotBlockCuriosity(t *testing.T) {
	e := open(t)
	installAll(t, e)
	b := wordBatch()
	b.Kinds[0].Templates["recall"].Concepts[0].ID = "words.colors"
	b.Notes = nil
	for i := range 40 {
		b.Notes = append(b.Notes, catalog.NoteIn{Key: fmt.Sprint(i), Kind: "helper/word", Fields: map[string]any{"word": fmt.Sprint(i), "meaning": "Number"}})
	}
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	at := e.Now().AddDate(0, 0, -7)
	for i := range 40 {
		review(t, e, fmt.Sprintf("helper:%d#recall", i), at, 1)
	}
	if _, err := e.QuickAdd("me", "fact", map[string]any{"topic": "curiosity", "text": "Some stars are blue."}); err != nil {
		t.Fatal(err)
	}
	l, err := session.ComputeLimits(e.DB, e.Now())
	if err != nil || l.DueNow != 40 || l.AllowedNew != 0 {
		t.Fatalf("backlog: %+v %v", l, err)
	}
	before := dump(t, e)
	q, err := e.ThreadOffer()
	if err != nil || q == nil {
		t.Fatal(q, err)
	}
	a, err := e.AnswerOffer("me", q.Key, "Venus", false)
	if err != nil || !a.Practice || !a.Right() {
		t.Fatal(a, err)
	}
	if _, err = e.StepThread("me", a.ID, "stop"); err != nil {
		t.Fatal(err)
	}
	s, err := e.StartSessionWith("me", engine.StartOptions{Topic: "me.curiosity"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil || c.View.Exercise != "fact" {
		t.Fatalf("no detour: %+v %v", c, err)
	}
	answerRight(t, e, c)
	if c, err := e.Advance("me", s.ID); err != nil || c != nil {
		t.Fatalf("detour did not end: %+v %v", c, err)
	}
	after, err := session.ComputeLimits(e.DB, e.Now())
	if err != nil || l != after || before["d_concept"] != dump(t, e)["d_concept"] {
		t.Fatalf("detour changed credit or budget: %+v %v", after, err)
	}
}

func TestOverlappingTargets(t *testing.T) {
	for _, kind := range []string{"answer", "reveal"} {
		t.Run(kind, func(t *testing.T) {
			e := open(t)
			a := presentWord(t, e, wordBatch())
			b := termRound(t, e)
			if _, err := e.Respond("me", a.Session.ID, a.Session.AttemptID, engine.Action{Kind: kind, Response: exercise.Response{Value: "blue"}}); err != nil {
				t.Fatal(err)
			}
			before := dump(t, e)
			if _, err := e.Respond("me", b.Session.ID, b.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: "blue"}}); err != engine.ErrStaleCard {
				t.Errorf("accepted overlapping attempt: %v", err)
			}
			after := dump(t, e)
			if after["d_concept"] != before["d_concept"] || after["d_card_memory"] != before["d_card_memory"] {
				t.Fatal("second credit")
			}
		})
	}
}

func TestUnscoredExercises(t *testing.T) {
	for _, format := range []string{"choice", "order"} {
		t.Run(format, func(t *testing.T) {
			e := open(t)
			b := wordBatch()
			k := &b.Kinds[0]
			tmpl := k.Templates["recall"]
			tmpl.Exercise = format
			if format == "order" {
				tmpl.Grading = "none"
				tmpl.Items = "items"
				k.Fields["items"] = catalog.FieldSpec{Type: "list"}
				b.Notes[0].Fields["items"] = []any{"one", "two"}
			} else {
				tmpl.Options = &catalog.OptionsSpec{From: "word", N: 3}
			}
			k.Templates["recall"] = tmpl
			if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
				t.Fatal(err)
			}
			s, err := e.StartSession("me", true, "test")
			if err != nil {
				t.Fatal(err)
			}
			c, err := e.Advance("me", s.ID)
			if err != nil || c == nil {
				t.Fatalf("advance: %v", err)
			}
			answerRight(t, e, c)
			sum, err := e.LearnerSummary()
			if err != nil || sum.AnsweredDay != 0 || sum.Limits.NewToday != 0 || dump(t, e)["d_card_memory"] != "" || dump(t, e)["d_concept"] != "" {
				t.Fatalf("unearned credit: %+v %v", sum, err)
			}
		})
	}
}

func TestSharedTargetPractice(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	answerRight(t, e, c)
	before := dump(t, e)
	s, err := e.StartSessionWith("me", engine.StartOptions{Topic: "demo.colors"})
	if err != nil {
		t.Fatal(err)
	}
	practice, err := e.Advance("me", s.ID)
	if err != nil || practice == nil || practice.Pool != "early" || practice.View.CardID != c.View.CardID {
		t.Fatalf("expected early repeat: %+v %v", practice, err)
	}
	if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "skip"}); err != engine.ErrStaleCard {
		t.Fatalf("same card accepted old attempt: %v", err)
	}
	answerRight(t, e, practice)
	after := dump(t, e)
	for _, table := range []string{"d_card_memory", "d_concept", "d_card_skill"} {
		if before[table] == "" || before[table] != after[table] {
			t.Errorf("early practice changed %s", table)
		}
	}
	sum, err := e.LearnerSummary()
	if err != nil || sum.Limits.NewToday != 1 || sum.AnsweredDay != 1 {
		t.Fatalf("practice counted again: %+v %v", sum, err)
	}
}

func TestChoicePrediction(t *testing.T) {
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.Formats = []string{"typed", "choice"}
	tmpl.Options = &catalog.OptionsSpec{From: "word", N: 3}
	b.Kinds[0].Templates["recall"] = tmpl
	b.Notes = append(b.Notes, catalog.NoteIn{Key: "two", Kind: "helper/word", Fields: map[string]any{"word": "green", "meaning": "Color of grass"}})
	if _, err := e.ApplyBatch("agent:helper", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetConfig("me", map[string]any{"formats": map[string]any{"demo": "choice"}}, false); err != nil {
		t.Fatal(err)
	}
	s, err := e.StartSession("me", false, "test")
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil || len(c.View.Options) != 2 {
		t.Fatalf("expected two options: %+v %v", c, err)
	}
	var data struct{ Predicted float64 }
	if err := onlyEvent(t, e, ledger.Presented).DataInto(&data); err != nil || data.Predicted != 0.75 {
		t.Fatalf("two choices at even odds: %+v %v", data, err)
	}
	answerRight(t, e, c)
	var d struct {
		Evidence struct {
			Format  string
			Options int
		}
	}
	if err := onlyEvent(t, e, ledger.Answered).DataInto(&d); err != nil || d.Evidence.Format != "choice" || d.Evidence.Options != 2 {
		t.Fatalf("bad evidence: %+v %v", d, err)
	}
}

func TestBudgetBoundary(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	if _, err := e.SetConfig("me", map[string]any{"timezone": "Europe/Madrid"}, false); err != nil {
		t.Fatal(err)
	}
	midnight := time.Date(2026, 3, 29, 22, 0, 0, 0, time.UTC)
	check := func(at time.Time, want int) {
		t.Helper()
		l, err := session.ComputeLimits(e.DB, at)
		if err != nil || l.NewToday != want {
			t.Fatalf("%v: %+v want %d %v", at, l, want, err)
		}
	}
	first := review(t, e, c.View.CardID, midnight.Add(-time.Minute), 1)
	review(t, e, c.View.CardID, midnight, 3)
	check(midnight.Add(-time.Second), 1)
	check(midnight, 0)
	if err := e.Void("me", first.ID, "correction"); err != nil {
		t.Fatal(err)
	}
	check(midnight.Add(-time.Second), 0)
	check(midnight, 1)
}

func TestEvidence(t *testing.T) {
	for _, tc := range []struct {
		format, action, verb, kind string
		scored                     bool
	}{
		{"typed", "know", ledger.Asserted, "self_report", false},
		{"typed", "reveal", ledger.Revealed, "exposure", false},
		{"typed", "wrong", ledger.Answered, "independent", true},
		{"reveal", "answer", ledger.Answered, "self_report", false},
		{"fact", "ack", ledger.Answered, "exposure", false},
		{"read", "finish", ledger.Finished, "engagement", false},
	} {
		t.Run(tc.action, func(t *testing.T) {
			e := open(t)
			b := wordBatch()
			tmpl := b.Kinds[0].Templates["recall"]
			tmpl.Exercise = tc.format
			tmpl.Schedule = "srs"
			if tc.format == "read" {
				tmpl.URL = "https://example.com"
			}
			b.Kinds[0].Templates["recall"] = tmpl
			if _, err := e.ApplyBatch("agent:helper", "agent:helper", b); err != nil {
				t.Fatal(err)
			}
			s, err := e.StartSession("me", true, "test")
			if err != nil {
				t.Fatal(err)
			}
			c, err := e.Advance("me", s.ID)
			if err != nil || c == nil {
				t.Fatalf("advance: %v", err)
			}
			if l, err := session.ComputeLimits(e.DB, e.Now()); err != nil || l.NewToday != 0 {
				t.Errorf("presentation spent budget: %+v %v", l, err)
			}
			a := engine.Action{Kind: tc.action}
			if a.Kind == "wrong" {
				a.Kind = "answer"
				a.Response = exercise.Response{Value: "red"}
			} else if a.Kind == "answer" {
				a.Response.Self = 4
			}
			if _, err := e.Respond("me", s.ID, c.Session.AttemptID, a); err != nil {
				t.Fatal(err)
			}
			expected := 0
			if tc.scored {
				expected = 1
			}
			for range 2 {
				st, err := session.Get(e.DB, s.ID)
				if err != nil || st.Answered != expected || st.Correct != 0 || st.CurrentCard != "" {
					t.Errorf("session: %+v %v", st, err)
				}
				sum, err := e.LearnerSummary()
				if err != nil || sum.Limits.NewToday != expected || sum.AnsweredDay != expected || sum.CorrectDay != 0 {
					t.Errorf("summary: %+v %v", sum, err)
				}
				state := dump(t, e)
				for _, table := range []string{"d_concept", "d_card_memory"} {
					if (state[table] != "") != tc.scored {
						t.Errorf("unexpected %s: %s", table, state[table])
					}
				}
				if err := e.Runner.Rebuild(); err != nil {
					t.Fatal(err)
				}
			}
			ev := onlyEvent(t, e, tc.verb)
			var d struct {
				Evidence struct{ Format, Kind, Method string }
			}
			if err := ev.DataInto(&d); err != nil || d.Evidence.Kind != tc.kind || d.Evidence.Format != tc.format || d.Evidence.Method == "" {
				t.Errorf("missing evidence: %+v %v", d, err)
			}
		})
	}
}
