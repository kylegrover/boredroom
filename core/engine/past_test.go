package engine_test

import (
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
)

// Undoing a mistaken answer removes its effect, not its record.
func TestUndoAnswer(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	fresh := dump(t, e)
	if _, err := e.Respond("me", c.Session.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: "green"}}); err != nil {
		t.Fatal(err)
	}
	list, more, err := e.PastAnswers("", 10)
	if err != nil || more || len(list) != 1 {
		t.Fatal(list, more, err)
	}
	a := list[0]
	if a.Prompt != "Color of a clear sky" || a.Given != "green" || a.Expected != "blue" || a.Correct || a.Undone || a.Kind != "independent" {
		t.Fatalf("%+v", a)
	}
	if err := e.UndoAnswer(a.ID); err != nil {
		t.Fatal(err)
	}
	after := dump(t, e)
	for _, table := range []string{"d_card_memory", "d_concept", "d_card_skill"} {
		if after[table] != fresh[table] {
			t.Errorf("%s still counts the answer", table)
		}
	}
	list, _, err = e.PastAnswers("", 10)
	if err != nil || len(list) != 1 || !list[0].Undone || list[0].Given != "green" {
		t.Fatal("the record is gone", list, err)
	}
	if e.UndoAnswer(a.ID) == nil {
		t.Fatal("undone twice")
	}
	if e.UndoAnswer(onlyEvent(t, e, ledger.SessionStart).ID) == nil || e.UndoAnswer("nope") == nil {
		t.Fatal("undid something that isn't an answer")
	}
}

func TestPastAnswersPages(t *testing.T) {
	e := mixEngine(t, 7, map[string]any{"session.size": 5.0})
	var seen []string
	before := ""
	for page := 0; ; page++ {
		list, more, err := e.PastAnswers(before, 3)
		if err != nil || page > 3 {
			t.Fatal(page, err)
		}
		for _, a := range list {
			if len(seen) > 0 && a.ID >= seen[len(seen)-1] {
				t.Fatal("out of order")
			}
			seen = append(seen, a.ID)
			before = a.ID
		}
		if !more {
			break
		}
	}
	if len(seen) != 7 {
		t.Fatal(seen)
	}
}
