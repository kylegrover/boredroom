package server_test

import (
	"net/url"
	"slices"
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
	all := strings.Join([]string{ids["Arland"], ids["Bovaria"], ids["Côte Caldera"]}, ",")
	run := func(id, mode, places, turns string) url.Values {
		return url.Values{"run": {id}, "mode": {mode}, "places": {places}, "turns": {turns}, "seconds": {"75"}, "gave_up": {"1"}}
	}
	zed, err := e.Board("far-reaches")
	if err != nil {
		t.Fatal(err)
	}
	named := `[{"do":"name","place":"` + ids["Arland"] + `","text":"arland","ms":0},{"do":"guess","text":"Bovria","ms":900},{"do":"point","place":"` + ids["Côte Caldera"] + `","ms":1200}]`
	for name, form := range map[string]url.Values{
		"unknown place":     run(ledger.NewID(), "name", "nope", "[]"),
		"place not dealt":   run(ledger.NewID(), "name", zed.Places[0].ID, named),
		"no run":            run("", "name", all, named),
		"erase move naming": run(ledger.NewID(), "erase", all, named),
		"unknown mode":      run(ledger.NewID(), "teleport", all, "[]"),
	} {
		if res := post(t, ts, "/maps/inner-sea", form); res.StatusCode != 400 {
			t.Fatalf("%s accepted: %d", name, res.StatusCode)
		}
	}
	// The page saves on finishing and again on Done; that is one game.
	id := ledger.NewID()
	for range 2 {
		res := post(t, ts, "/maps/inner-sea", run(id, "name", all, named))
		if res.StatusCode != 303 || !strings.Contains(res.Header.Get("Location"), "Saved") {
			t.Fatalf("finish: %d %s", res.StatusCode, res.Header.Get("Location"))
		}
	}
	_, list, _ = get(t, ts, "/maps")
	if !strings.Contains(list, "best 1/3 · 1:15") {
		t.Fatalf("best score missing: %.800s", list)
	}
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: engine.BoardFinished})
	if err != nil || len(evs) != 1 || evs[0].V != 2 {
		t.Fatalf("want one finished game, got %d %v", len(evs), err)
	}
	var d struct {
		Got, Missed, Hinted, Left []string
		Turns                     []engine.BoardTurn
		GaveUp                    bool `json:"gave_up"`
	}
	if evs[0].DataInto(&d); len(d.Got) != 1 || len(d.Missed) != 0 || len(d.Hinted) != 1 || len(d.Left) != 2 || len(d.Turns) != 3 || d.Turns[1].Text != "Bovria" ||
		!d.GaveUp || evs[0].ConceptID != "test.place.inner-sea" {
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
	p := []string{g.Places[0].ID, g.Places[1].ID, g.Places[2].ID}
	pick := func(want, got string) engine.BoardTurn { return engine.BoardTurn{Do: "pick", Place: want, Got: got} }
	run := engine.BoardRun{Run: ledger.NewID(), Board: "inner-sea", Mode: engine.BoardErase, Places: p, Seconds: 40, GaveUp: true, Turns: []engine.BoardTurn{
		pick(p[0], p[1]), pick(p[0], p[0]), // second try
		pick(p[1], p[2]), pick(p[1], p[2]), pick(p[1], p[2]), {Do: "skip", Place: p[1]}, {Do: "skip", Place: p[2]}, pick(p[1], p[1]), // shown, then clicked
	}}
	if sc, err := e.FinishBoard("me", run); err != nil || sc.Found != 1 || sc.Wrong != 4 {
		t.Fatal(sc, err)
	}
	run.Turns = nil // a retry can't change what was saved
	if sc, err := e.FinishBoard("me", run); err != nil || sc.Found != 1 {
		t.Fatal(sc, err)
	}
	ev, err := ledger.List(e.DB, ledger.Filter{Verb: engine.BoardFinished})
	if err != nil || len(ev) != 1 {
		t.Fatal(len(ev), err)
	}
	var d struct{ Got, Missed, Left []string }
	if ev[0].DataInto(&d); !slices.Equal(d.Got, p[:1]) || !slices.Equal(d.Missed, p[1:2]) || !slices.Equal(d.Left, p[2:]) {
		t.Fatalf("a skipped place isn't a missed one: %+v", d)
	}
	b, err := e.Board("inner-sea")
	if err != nil || b.EraseBest == nil || b.EraseBest.Found != 1 || b.EraseBest.Wrong != 4 || b.ErasePlays != 1 || b.Plays != 0 {
		t.Fatalf("erase results kept apart from naming: %+v %v", b.BoardInfo, err)
	}
	if err := e.Void("me", ev[0].ID, "misplayed"); err != nil {
		t.Fatal(err)
	}
	if b, err := e.Board("inner-sea"); err != nil || b.ErasePlays != 0 {
		t.Fatal("a voided game still counts", err)
	}
	if ans, _ := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered}); len(ans) != 0 {
		t.Fatal("erasing wrote answers")
	}
}
