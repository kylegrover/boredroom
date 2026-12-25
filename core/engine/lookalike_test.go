package engine_test

import (
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
)

// A near miss that spells another card's answer is that answer, not a typo.
func TestTypoIsNotAnotherAnswer(t *testing.T) {
	for given, want := range map[string]bool{"cesium": true, "cesiun": true, "cerium": false, "Cérium": false} {
		e := open(t)
		b := wordBatch()
		b.Notes = []catalog.NoteIn{
			{Key: "cs", Kind: "helper/word", Fields: map[string]any{"word": "Cesium", "meaning": "Cs"}},
			{Key: "ce", Kind: "helper/word", Fields: map[string]any{"word": "Cerium", "meaning": "Ce"}},
		}
		if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
			t.Fatal(err)
		}
		s, err := e.StartSession("me", false, "test")
		if err != nil {
			t.Fatal(err)
		}
		for {
			c, err := e.Advance("me", s.ID)
			if err != nil || c == nil {
				t.Fatal(c, err)
			}
			if c.View.CardID != "helper:cs#recall" {
				answerRight(t, e, c)
				continue
			}
			out, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: given}})
			if err != nil || out.Result.Correct == nil || *out.Result.Correct != want {
				t.Fatalf("%q: %+v %v", given, out, err)
			}
			break
		}
		if n, _ := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered}); len(n) == 0 {
			t.Fatal("nothing recorded")
		}
	}
}
