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
	if !strings.Contains(list, "best 2/3 · 1:15") {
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

// Erase the map shares regions with Name every country but keeps its own
// results: it records the mode and wrong clicks, and never answers.
func TestEraseTheMap(t *testing.T) {
	e, ts := setup(t)
	if _, err := e.ApplyBatch("agent:test", "agent:test", boardBatch()); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	code, page, _ := get(t, ts, "/maps/inner-sea/erase")
	if code != 200 || !strings.Contains(page, `id="erase"`) || !strings.Contains(page, "/static/erase.js") ||
		strings.Contains(page, "board-input") || strings.Count(page, `data-place="`) != 3 {
		t.Fatalf("erase page %d: %.400s", code, page)
	}
	if code, _, _ := get(t, ts, "/maps/nowhere/erase"); code != 404 {
		t.Fatalf("unknown erase board: %d", code)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("viewing the erase map wrote history")
	}
	g, err := e.Board("inner-sea")
	if err != nil {
		t.Fatal(err)
	}
	res := post(t, ts, "/maps/inner-sea", url.Values{"mode": {"erase"}, "found": {g.Places[0].ID + "," + g.Places[1].ID},
		"seconds": {"40"}, "wrong": {"4"}})
	if res.StatusCode != 303 || !strings.Contains(res.Header.Get("Location"), "4+wrong+clicks") {
		t.Fatalf("finish: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if res := post(t, ts, "/maps/inner-sea", url.Values{"mode": {"teleport"}}); res.StatusCode != 303 {
		t.Fatalf("unknown mode should fall back to naming: %d", res.StatusCode)
	}
	b, err := e.Board("inner-sea")
	if err != nil || b.EraseBest == nil || b.EraseBest.Found != 2 || b.EraseBest.Wrong != 4 || b.ErasePlays != 1 || b.Plays != 1 {
		t.Fatalf("erase results kept apart from naming: %+v %v", b.BoardInfo, err)
	}
	if _, err := e.FinishBoard("me", "inner-sea", "teleport", nil, 1, 0, false); err == nil {
		t.Fatal("engine accepted an unknown mode")
	}
	if ans, _ := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered}); len(ans) != 0 {
		t.Fatal("erasing wrote answers")
	}
}
