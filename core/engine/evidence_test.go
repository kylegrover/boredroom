package engine_test

import (
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/session"
)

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
			a := engine.Action{Kind: tc.action}
			if a.Kind == "wrong" {
				a.Kind = "answer"
				a.Response = exercise.Response{Value: "red"}
			} else if a.Kind == "answer" {
				a.Response.Self = 4
			}
			if _, err := e.Respond("me", s.ID, c.View.CardID, c.Session.AttemptID, a); err != nil {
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
				if err != nil || sum.AnsweredDay != expected || sum.CorrectDay != 0 {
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
