package engine_test

import (
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
)

// With form grading a near miss is a different word form, not a typo.
func TestFormGrading(t *testing.T) {
	for _, tc := range []struct {
		given   string
		correct bool
		note    string
	}{
		{"cociné", true, ""}, {"Cociné", true, ""}, {"cocine", true, "accents"},
		{"cocino", false, "ending"}, {"cocinó", false, "ending"}, {"bailar", false, ""},
	} {
		e := open(t)
		b := wordBatch()
		b.Kinds[0].Templates = map[string]catalog.TemplateSpec{"gap": {Exercise: "cloze", Text: "{{meaning}}", Grading: "form", Concepts: []catalog.ConceptRef{{ID: "demo.verbs", Weight: 1}}}}
		b.Notes = []catalog.NoteIn{{Key: "one", Kind: "helper/word", Fields: map[string]any{"word": "cocinar", "meaning": "Anoche [[cociné::cocinar, yo]] arroz."}}}
		if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
			t.Fatal(err)
		}
		s, err := e.StartSession("me", false, "test")
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Advance("me", s.ID)
		if err != nil || c == nil || c.View.Exercise != "cloze" {
			t.Fatal(c, err)
		}
		out, err := e.Respond("me", c.Session.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: tc.given}})
		if err != nil || out.Result.Correct == nil || *out.Result.Correct != tc.correct {
			t.Fatalf("%q: %+v %v", tc.given, out, err)
		}
		if n := out.Result.Note; (tc.note == "") != (n == "") || !strings.Contains(n, tc.note) {
			t.Fatalf("%q: note %q", tc.given, n)
		}
		list, _, err := e.PastAnswers("", 1)
		if err != nil || len(list) != 1 || list[0].Kind != "independent" || list[0].Correct != tc.correct {
			t.Fatal(list, err)
		}
	}
}
