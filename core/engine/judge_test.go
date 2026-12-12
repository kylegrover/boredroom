package engine_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/judge"
	"github.com/kylegrover/boredroom/core/ledger"
)

// fakeJudge accepts one given answer and counts its calls.
type fakeJudge struct {
	accept string
	calls  []judge.Question
}

func (f *fakeJudge) Accepts(_ context.Context, q judge.Question) (bool, error) {
	f.calls = append(f.calls, q)
	return q.Given == f.accept, nil
}

func termRound(t *testing.T, e *engine.Engine) *engine.Shown {
	t.Helper()
	s, err := e.StartSession("me", true, "test")
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil {
		t.Fatalf("no card: %v", err)
	}
	if c.View.Exercise != "typed" {
		t.Fatalf("term card shown as %s", c.View.Exercise)
	}
	return c
}

func answer(t *testing.T, e *engine.Engine, c *engine.Shown, given string) *exercise.Result {
	t.Helper()
	out, err := e.Respond("me", c.Session.ID, c.View.CardID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: given}})
	if err != nil {
		t.Fatal(err)
	}
	return out.Result
}

func TestJudge(t *testing.T) {
	e := open(t)
	if _, err := e.QuickAdd("me", "term", map[string]any{"prompt": "Largest planet?", "answer": "Jupiter"}); err != nil {
		t.Fatal(err)
	}
	fj := &fakeJudge{accept: "the gas giant Jupiter"}
	e.Judge = fj

	// Fuzzy matching handles a typo by itself; the judge isn't asked.
	if r := answer(t, e, termRound(t, e), "Jupitr"); r.Correct == nil || !*r.Correct || r.Judged != "" {
		t.Errorf("typo: %+v", r)
	}
	if len(fj.calls) != 0 {
		t.Errorf("judge asked about a fuzzy match")
	}

	// Fuzzy matching rejects this; the judge accepts it.
	r := answer(t, e, termRound(t, e), "the gas giant Jupiter")
	if r.Correct == nil || !*r.Correct || r.Judged != "ai" {
		t.Errorf("judged answer: %+v", r)
	}
	if len(fj.calls) != 1 || fj.calls[0].Expected[0] != "Jupiter" || fj.calls[0].Model == "" {
		t.Errorf("judge calls: %+v", fj.calls)
	}
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered, Desc: true, Limit: 1})
	if err != nil || len(evs) == 0 {
		t.Fatal(err)
	}
	var data map[string]any
	json.Unmarshal([]byte(evs[0].Data), &data)
	if evidence := data["evidence"].(map[string]any); evidence["judge_verdict"] != "accepted" || evidence["judge_model"] != fj.calls[0].Model {
		t.Fatalf("missing original judgment: %v", evidence)
	}
	if data["judged"] != "ai" {
		t.Errorf("answered event doesn't record the judge: %s", evs[0].Data)
	}

	// The judge says no: wrong.
	if r := answer(t, e, termRound(t, e), "Saturn"); r.Correct == nil || *r.Correct {
		t.Errorf("rejected answer graded right: %+v", r)
	}

	// Turned off in settings: never asked.
	if _, err := e.SetConfigValue("me", "judge.enabled", "false"); err != nil {
		t.Fatal(err)
	}
	n := len(fj.calls)
	if r := answer(t, e, termRound(t, e), "the gas giant Jupiter"); r.Correct == nil || *r.Correct {
		t.Errorf("judge used while off: %+v", r)
	}
	if len(fj.calls) != n {
		t.Errorf("judge asked while off")
	}
}

func TestJudgePrompt(t *testing.T) {
	p := judge.Prompt(judge.Question{Prompt: "Capital of Peru?", Expected: []string{"Lima"}, Given: "lima city"})
	for _, want := range []string{"Capital of Peru?", "Lima", "lima city"} {
		if !contains(p, want) {
			t.Errorf("prompt lacks %q: %s", want, p)
		}
	}
	for reply, want := range map[string]bool{"yes": true, "Yes.": true, "no": false, "No, that's a different city": false, "": false, "maybe": false} {
		if got, _ := judge.Parse(reply); got != want {
			t.Errorf("Parse(%q) = %v", reply, got)
		}
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
