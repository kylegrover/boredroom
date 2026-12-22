package server_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
)

func TestPlacePage(t *testing.T) {
	e, ts := setup(t)
	b := boardBatch()
	b.Notes[1].Fields["name"] = "New Arland" // contains another place's name
	str := catalog.FieldSpec{Type: "string"}
	b.Kinds = append(b.Kinds, catalog.KindSpec{ID: "test/motto", Version: 1,
		Fields: map[string]catalog.FieldSpec{"land": {Type: "string", Primary: true}, "key": {Type: "string", Key: true}, "motto": str},
		Templates: map[string]catalog.TemplateSpec{"motto": {Exercise: "typed", Prompt: "{{land}}", Answer: "{{motto}}",
			Concepts: []catalog.ConceptRef{{ID: "test.motto", Weight: 1}, {ID: "test.land.{{key}}", Weight: .3}}}}},
		catalog.KindSpec{ID: "test/tale", Version: 1,
			Fields: map[string]catalog.FieldSpec{"key": {Type: "string", Key: true}, "ask": {Type: "text", Primary: true}, "reply": str},
			Templates: map[string]catalog.TemplateSpec{"tale": {Exercise: "typed", Prompt: "{{ask}}", Answer: "{{reply}}",
				Concepts: []catalog.ConceptRef{{ID: "test.tale.{{key}}", Weight: 1}}}}})
	for key, land := range map[string]string{"ma": "Arland", "mb": "New Arland"} {
		b.Notes = append(b.Notes, catalog.NoteIn{Kind: "test/motto", Fields: map[string]any{"key": key, "land": land, "motto": "onward"}})
	}
	for key, x := range map[string][2]string{
		"named":  {"What do people in Arland drink?", "teawater"},
		"secret": {"Which land has two moons?", "Arland"},
		"other":  {"Who founded New Arland?", "nobody"},
		"part":   {"Why are Arlanders tall?", "milk"},
	} {
		b.Notes = append(b.Notes, catalog.NoteIn{Kind: "test/tale", Fields: map[string]any{"key": key, "ask": x[0], "reply": x[1]}})
	}
	if _, err := e.ApplyBatch("me", "agent:test", b); err != nil {
		t.Fatal(err)
	}
	w, err := e.World()
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, p := range w.Places {
		if p.Name == "Arland" {
			id = p.ID
		}
	}
	path := "/world/" + url.PathEscape(id)
	before, _ := ledger.LastID(e.DB)
	code, page, _ := get(t, ts, path)
	if code != 200 || !strings.Contains(page, "Not tried yet") || !strings.Contains(page, "onward") || !strings.Contains(page, `value="test.land.ma"`) {
		t.Fatal("page", code)
	}
	if !strings.Contains(page, "What do people in Arland drink?") || strings.Contains(page, "teawater") {
		t.Fatal("an unanswered question should show without its answer")
	}
	for _, s := range []string{"two moons", "New Arland?", "Arlanders", "ZgotmplZ"} {
		if strings.Contains(page, s) {
			t.Fatal("shouldn't show", s)
		}
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("opening a page wrote history")
	}
	s, err := e.StartSessionWith("me", engine.StartOptions{ReplaceOpen: true, Topic: "test.tale.secret"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil {
		t.Fatal(c, err)
	}
	if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: "Arland"}}); err != nil {
		t.Fatal(err)
	}
	if _, page, _ := get(t, ts, path); !strings.Contains(page, "two moons") {
		t.Fatal("an answered story should join the page")
	}
	if code, _, _ := get(t, ts, "/world/nope"); code != 404 {
		t.Fatal(code)
	}
}
