package engine_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/core/session"
)

const testDeck = "helper/word#recall"

func gameEngine(t *testing.T) *engine.Engine {
	t.Helper()
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	tmpl.GameAliases = "azure"
	b.Kinds[0].Templates["recall"] = tmpl
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestBatchPracticeAndLaterCheck(t *testing.T) {
	e := gameEngine(t)
	id, err := e.StartGame(testDeck, "batch")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		value string
		copy  bool
	}{{"blue", true}, {"azure", true}, {"azure", false}, {"red", false}, {"azure", true}, {"blue", false}, {"blue", false}} {
		g, err := e.Game(id)
		if err != nil {
			t.Fatal(err)
		}
		if g.Copying() != step.copy || g.End != "" {
			t.Fatal(step, g)
		}
		if err = e.PlayGame(id, g.Turn, "guess", 0, step.value); err != nil {
			t.Fatal(err)
		}
		if err = e.PlayGame(id, g.Turn, "guess", 0, step.value); !errors.Is(err, engine.ErrGameTurn) {
			t.Fatal("duplicate", err)
		}
	}
	g, err := e.Game(id)
	if err != nil || g.End != "Complete" || g.Best != 2 || g.Scores[0].Attempts != 4 {
		t.Fatal(g, err)
	}
	if _, err := e.AppendEvent("me", &ledger.Event{Verb: ledger.GameTurn}); err == nil {
		t.Fatal("forged game")
	}
	if err := e.Void("me", g.Turn, "retry"); err == nil {
		t.Fatal("reopened game")
	}
	if evs, _ := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered}); len(evs) != 0 {
		t.Fatal("practice counted as a check")
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	g, err = e.Game(id)
	if err != nil || g.End != "Complete" {
		t.Fatal(g, err)
	}
	for _, table := range []string{"d_card_memory", "d_card_skill", "d_concept"} {
		if dump(t, e)[table] != "" {
			t.Fatal(table)
		}
	}
	s, err := e.StartSession("me", false, "test")
	if err != nil {
		t.Fatal(err)
	}
	if c, err := e.Advance("me", s.ID); err != nil || c != nil {
		t.Fatal("immediate retry", c, err)
	}
	now := e.Now().Add(session.GameCooldown + time.Minute)
	e.Now = func() time.Time { return now }
	s, err = e.StartSession("me", false, "test")
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil {
		t.Fatal("missing delayed check", err)
	}
	answerRight(t, e, c)
	if dump(t, e)["d_card_memory"] == "" {
		t.Fatal("delayed check did not schedule")
	}
}

func TestSprintKeepsOriginalAnswers(t *testing.T) {
	e := gameEngine(t)
	id, err := e.StartGame(testDeck, "sprint")
	if err != nil {
		t.Fatal(err)
	}
	b := wordBatch()
	b.Kinds[0].Version++
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.Answer = "changed"
	b.Kinds[0].Templates["recall"] = tmpl
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	if err := e.PlayGame(id, id, "guess", 0, "changed"); err != nil {
		t.Fatal(err)
	}
	g, err := e.Game(id)
	if err != nil || g.Count() != 0 {
		t.Fatal(g, err)
	}
	if err := e.PlayGame(id, g.Turn, "guess", 0, "blue"); err != nil {
		t.Fatal(err)
	}
	g, err = e.Game(id)
	if err != nil || g.End != "Complete" || g.Count() != 1 || g.Scores[0].Attempts != 2 {
		t.Fatal(g, err)
	}
}

func TestPairsAvoidAmbiguity(t *testing.T) {
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	b.Kinds[0].Templates["recall"] = tmpl
	b.Notes = append(b.Notes,
		catalog.NoteIn{Key: "two", Kind: "helper/word", Fields: map[string]any{"word": "green", "meaning": "Color of grass"}},
		catalog.NoteIn{Key: "three", Kind: "helper/word", Fields: map[string]any{"word": "teal | Blúe! | green", "meaning": "Between blue and green"}},
	)
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	// Even if teal is drawn first it can't block the only playable pair.
	for range 8 {
		id, err := e.StartGame(testDeck, "pairs")
		if err != nil {
			t.Fatal(err)
		}
		g, err := e.Game(id)
		if err != nil || len(g.Items) != 2 || g.Items[0].Answers[0] == "teal" || g.Items[1].Answers[0] == "teal" {
			t.Fatal("ambiguous board", g, err)
		}
	}
	b.Notes[1].Fields["meaning"] = "Color of a clear sky"
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	if _, err := e.StartGame(testDeck, "pairs"); !errors.Is(err, engine.ErrNoPairs) {
		t.Fatal("identical prompts", err)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("impossible board wrote history")
	}
}

func TestPairsPinnedPractice(t *testing.T) {
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	b.Kinds[0].Templates["recall"] = tmpl
	b.Notes = append(b.Notes, catalog.NoteIn{Key: "two", Kind: "helper/word", Fields: map[string]any{"word": "green", "meaning": "Color of grass"}})
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	now := e.Now()
	e.Now = func() time.Time { return now }
	for _, key := range []string{"one", "two"} {
		review(t, e, "helper:"+key+"#recall", now, 4)
	}
	before := dump(t, e)["d_card_memory"]
	now = now.Add(time.Hour)
	id, err := e.StartGame(testDeck, "pairs")
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Game(id)
	if err != nil || len(g.Order) != 2 || g.Order[0] == g.Order[1] {
		t.Fatal(g, err)
	}
	if evs, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.GameShown}); err != nil || len(evs) != 2 {
		t.Fatal("expected both sides on display", err)
	}
	for _, action := range []string{"guess", "auto", "pair"} {
		if err := e.PlayGame(id, id, action, 0, "99"); !errors.Is(err, engine.ErrGameAction) {
			t.Fatal("accepted invalid move", action, err)
		}
	}
	wrong := strconv.Itoa(slices.Index(g.Order, 1))
	if err := e.PlayGame(id, id, "pair", 0, wrong); err != nil {
		t.Fatal(err)
	}
	if err := e.PlayGame(id, id, "pair", 0, wrong); !errors.Is(err, engine.ErrGameTurn) {
		t.Fatal("repeated turn", err)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	resume, err := e.Game(id)
	if err != nil || !slices.Equal(g.Order, resume.Order) || resume.Count() != 0 || resume.Scores[0].Attempts != 1 || resume.Scores[1].Attempts != 0 {
		t.Fatal(resume, err)
	}
	if err := e.PlayGame(id, resume.Turn, "finish", 0, ""); err != nil {
		t.Fatal(err)
	}
	if turn := onlyEvent(t, e, ledger.GameTurn); turn.CardID != g.Items[0].Card || turn.Response != wrong {
		t.Fatal("expected just the attempted prompt and answer position", turn)
	}
	if dump(t, e)["d_card_memory"] != before {
		t.Fatal("pairing changed memory")
	}
	now = now.Add(session.GameCooldown + time.Minute)
	s, err := e.StartSession("me", false, "test")
	if err != nil {
		t.Fatal(err)
	}
	if c, err := e.Advance("me", s.ID); err != nil || c != nil {
		t.Fatal("mismatching visible tiles brought a check forward", c, err)
	}
}

func TestSprintDeadlineAndOpenQuestion(t *testing.T) {
	e := gameEngine(t)
	s, err := e.StartSession("me", false, "test")
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil {
		t.Fatal(err)
	}
	id, err := e.StartGame(testDeck, "sprint")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.PlayGame(id, id, "guess", 0, "red"); err != nil {
		t.Fatal(err)
	}
	g, err := e.Game(id)
	if err != nil {
		t.Fatal(err)
	}
	e.Now = func() time.Time { return time.UnixMilli(g.Deadline) }
	if err = e.PlayGame(id, g.Turn, "guess", 0, "blue"); err != nil {
		t.Fatal(err)
	}
	g, err = e.Game(id)
	if err != nil || g.End == "" || g.Count() != 0 || g.Scores[0].Attempts != 1 {
		t.Fatal(g, err)
	}
	answerRight(t, e, c)
	d, err := model.EvidenceFor(onlyEvent(t, e, ledger.Answered))
	if err != nil || d.Kind != "practice" || d.Assistance != "recent_game" || dump(t, e)["d_card_memory"] != "" {
		t.Fatal(d, err)
	}
}

// A game miss on a learned card brings it back for a real graded check
// once the cooldown passes, even though it isn't due. The miss itself
// writes nothing to memory; the check is what counts.
func TestGameMissBringsCheckForward(t *testing.T) {
	e := open(t)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	b.Kinds[0].Templates["recall"] = tmpl
	tmpl.Prompt, tmpl.Answer, tmpl.GameDeck = tmpl.Answer, tmpl.Prompt, ""
	b.Kinds[0].Templates["reverse"] = tmpl
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	const card, reverse = "helper:one#recall", "helper:one#reverse"
	start := e.Now()
	review(t, e, card, start, 4) // Easy: days until due, not a learning step
	review(t, e, reverse, start, 4)
	before := dump(t, e)["d_card_memory"]

	now := start.Add(time.Hour)
	e.Now = func() time.Time { return now }
	nothingDue := func(why string) {
		t.Helper()
		s, err := e.StartSession("me", false, "test")
		if err != nil {
			t.Fatal(err)
		}
		if c, err := e.Advance("me", s.ID); err != nil || c != nil {
			t.Fatal(why, c, err)
		}
	}
	nothingDue("card isn't due yet")

	id, err := e.StartGame(testDeck, "sprint")
	if err != nil {
		t.Fatal(err)
	}
	g, _ := e.Game(id)
	if err := e.PlayGame(id, g.Turn, "guess", 0, "wrong"); err != nil {
		t.Fatal(err)
	}
	if dump(t, e)["d_card_memory"] != before {
		t.Fatal("a game miss changed memory")
	}
	nothingDue("checked straight after the game (cooldown)")

	now = now.Add(session.GameCooldown + time.Minute)
	s, err := e.StartSession("me", false, "test")
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil || c.View.CardID != card || c.Pool != "due" {
		t.Fatalf("missed card didn't come back for a check: %+v %v", c, err)
	}
	answerRight(t, e, c)
	// Once checked, the miss is used up: it doesn't keep returning.
	nothingDue("miss should not bring the reverse direction forward")
}
