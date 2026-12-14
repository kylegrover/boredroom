package server_test

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

// Two fictional regions; the far one must not show up on the near board.
func boardBatch() catalog.NoteBatch {
	n := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	note := func(key, name, area, aliases string, x, y float64) catalog.NoteIn {
		d := "M" + n(x) + " " + n(y) + "L" + n(x+4) + " " + n(y) + "L" + n(x+4) + " " + n(y+3) + "L" + n(x) + " " + n(y+3) + "Z"
		return catalog.NoteIn{Kind: "test/land", Fields: map[string]any{"key": key, "name": name, "area": area, "aliases": aliases,
			"shape": d, "bbox": []any{x, y, x + 4, y + 3}}}
	}
	return catalog.NoteBatch{
		Kinds: []catalog.KindSpec{{
			ID: "test/land", Version: 1,
			Fields: map[string]catalog.FieldSpec{
				"key": {Type: "string", Key: true}, "name": {Type: "string", Primary: true}, "area": {Type: "string"},
				"aliases": {Type: "string"}, "shape": {Type: "shape"}, "bbox": {Type: "bbox"},
			},
			Templates: map[string]catalog.TemplateSpec{
				"locate": {Exercise: "map", Title: "Find {{name}}", Requires: []string{"area"},
					Map:      &catalog.MapSpec{Mode: "locate", Shape: "shape", BBox: "bbox", Near: "area", Label: "name"},
					Concepts: []catalog.ConceptRef{{ID: "test.place.{{area}}", Weight: 1}}},
			},
		}},
		Notes: []catalog.NoteIn{
			note("a", "Arland", "Inner Sea", "", 0, 0),
			note("b", "Bovaria", "Inner Sea", "Bova", 5, 0),
			note("c", "Côte Caldera", "Inner Sea", "", 0, 4),
			note("z", "Zed", "Far Reaches", "", 80, 40),
			note("y", "Yon", "Far Reaches", "", 85, 40),
		},
	}
}

func TestClearTheMap(t *testing.T) {
	e, ts := setup(t)
	b := boardBatch()
	b.Kinds[0].Templates["locate"].Map.Groups = map[string][]string{"Both shores": {"Inner Sea", "Far Reaches"}}
	if _, err := e.ApplyBatch("agent:test", "agent:test", b); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	wide, err := e.Board("wide-both-shores")
	if err != nil || len(wide.Places) != 5 || wide.Concept != "" {
		t.Fatalf("combined map: %v %v", wide, err)
	}
	_, list, _ := get(t, ts, "/maps")
	if !strings.Contains(list, `href="/maps/inner-sea"`) || !strings.Contains(list, "3 countries") || !strings.Contains(list, `href="/maps/far-reaches"`) {
		t.Fatalf("board list: %.600s", list)
	}
	code, page, _ := get(t, ts, "/maps/inner-sea")
	if code != 200 || !strings.Contains(page, "Arland") || !strings.Contains(page, "Bova") || strings.Contains(page, "Zed") {
		t.Fatalf("board page %d: names, aliases or other regions wrong", code)
	}
	if strings.Count(page, `data-place="`) != 3 {
		t.Fatal("expected three places on the board")
	}
	if code, _, _ := get(t, ts, "/maps/nowhere"); code != 404 {
		t.Fatalf("unknown board: %d", code)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("viewing maps wrote history")
	}

	g, err := e.Board("inner-sea")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, p := range g.Places {
		ids[p.Name] = p.ID
	}
	if res := post(t, ts, "/maps/inner-sea", url.Values{"found": {ids["Zed"] + "," + "nope"}, "seconds": {"9"}}); res.StatusCode != 400 {
		t.Fatalf("foreign place accepted: %d", res.StatusCode)
	}
	res := post(t, ts, "/maps/inner-sea", url.Values{"found": {ids["Arland"] + "," + ids["Bovaria"] + "," + ids["Arland"]}, "seconds": {"75"}, "gave_up": {"1"}})
	if res.StatusCode != 303 || !strings.Contains(res.Header.Get("Location"), "Saved") {
		t.Fatalf("finish: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, list, _ = get(t, ts, "/maps")
	if !strings.Contains(list, "best 2/3 in 1:15") {
		t.Fatalf("best score missing: %.800s", list)
	}
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: engine.BoardFinished})
	if err != nil || len(evs) != 1 {
		t.Fatalf("want one finished game, got %d %v", len(evs), err)
	}
	var d struct {
		Missed []string `json:"missed"`
		GaveUp bool     `json:"gave_up"`
	}
	if evs[0].DataInto(&d); len(d.Missed) != 1 || d.Missed[0] != ids["Côte Caldera"] || !d.GaveUp || evs[0].ConceptID != "test.place.inner-sea" {
		t.Fatalf("event data: %+v concept %s", d, evs[0].ConceptID)
	}
	// A game is not a test: no answers, no reviews, no skill.
	sum, err := e.LearnerSummary()
	if err != nil || sum.AnsweredDay != 0 || sum.Limits.NewToday != 0 {
		t.Fatal("a map game counted as tested practice")
	}
	if ans, _ := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered}); len(ans) != 0 {
		t.Fatal("a map game wrote answers")
	}
}
