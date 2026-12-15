package engine_test

import (
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
)

// Browse reads like a list for people: cloze markup becomes the sentence,
// ids and answer-variant lists are left out, and items sort by name.
func TestBrowseIsReadable(t *testing.T) {
	e := open(t)
	b := catalog.NoteBatch{
		Kinds: []catalog.KindSpec{{
			ID: "helper/line", Version: 1,
			Fields: map[string]catalog.FieldSpec{
				"key": {Type: "string", Key: true}, "text": {Type: "text", Primary: true},
				"meaning": {Type: "string"}, "accept": {Type: "list"}, "wikidata": {Type: "string"},
				"answer": {Type: "string"}, "topic": {Type: "concept"},
			},
			Templates: map[string]catalog.TemplateSpec{
				"say": {Exercise: "typed", Prompt: "{{meaning}}", Answer: "{{answer}}", Requires: []string{"answer"},
					Concepts: []catalog.ConceptRef{{ID: "test.lines", Weight: 1}}},
			},
		}},
		Notes: []catalog.NoteIn{
			{Kind: "helper/line", Fields: map[string]any{"key": "b", "text": "Ayer [[fui::ir]] al cine.", "meaning": "I went",
				"accept": []any{"Ayer fui al cine."}, "wikidata": "Q1", "answer": "fui | fuí", "topic": "test.lines"}},
			{Kind: "helper/line", Fields: map[string]any{"key": "a", "text": "Ábaco", "meaning": "abacus", "answer": "ábaco", "topic": "test.lines"}},
		},
	}
	if _, err := e.ApplyBatch("agent:helper", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	notes, _, err := e.Browse("test.lines", 10)
	if err != nil || len(notes) != 2 {
		t.Fatalf("%v %v", notes, err)
	}
	if notes[0].Title != "Ábaco" || notes[1].Title != "Ayer fui al cine." {
		t.Fatalf("want accent-insensitive name order and plain cloze text, got %q, %q", notes[0].Title, notes[1].Title)
	}
	var fields []string
	for _, f := range notes[1].Fields {
		fields = append(fields, f.Name+"="+f.Value)
	}
	got := strings.Join(fields, "; ")
	if strings.Contains(got, "Wikidata") || strings.Contains(got, "Accept") || strings.Contains(got, "Topic") || strings.Contains(got, "fuí") {
		t.Fatalf("ids, repeated lists, concepts or answer variants shown: %s", got)
	}
	if !strings.Contains(got, "Answer=fui") || !strings.Contains(got, "Meaning=I went") {
		t.Fatalf("useful fields missing: %s", got)
	}
}
