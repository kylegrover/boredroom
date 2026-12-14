package server_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
)

func TestGamesPage(t *testing.T) {
	e, ts := setup(t)
	b := boardBatch()
	k := &b.Kinds[0]
	k.Templates = map[string]catalog.TemplateSpec{"name": {GameDeck: "Names", Exercise: "typed", Prompt: "{{key}}", Answer: "{{name}}", Concepts: []catalog.ConceptRef{{ID: "test.names", Weight: 1}}}}
	if _, err := e.ApplyBatch("me", "agent:test", b); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	if code, page, _ := get(t, ts, "/games"); code != 200 || !strings.Contains(page, "Names") || !strings.Contains(page, "5 available") {
		t.Fatal("missing deck", code)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("opening menu wrote history")
	}
	start := func(mode string) string {
		t.Helper()
		res := post(t, ts, "/games", url.Values{"deck": {"test/land#name"}, "mode": {mode}})
		if res.StatusCode != 303 {
			t.Fatal(res.StatusCode)
		}
		return res.Header.Get("Location")
	}
	path := start("sprint")
	id := strings.TrimPrefix(path, "/games/")
	before, _ = ledger.LastID(e.DB)
	code, page, _ := get(t, ts, path)
	if code != 200 || !strings.Contains(page, "game-clock") || strings.Contains(page, "Arland") || strings.Count(page, `name="guess"`) != 5 {
		t.Fatal("sprint leaked a key or failed to render", code)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("reload wrote history")
	}
	turn := id
	for _, guess := range []string{"wrong", "wrong again"} {
		res := post(t, ts, path, url.Values{"turn": {turn}, "index": {"0"}, "action": {"guess"}, "guess": {guess}})
		if res.StatusCode != 303 {
			t.Fatal(res.StatusCode)
		}
		g, err := e.Game(id)
		if err != nil {
			t.Fatal(err)
		}
		turn = g.Turn
	}
	if res := post(t, ts, path, url.Values{"turn": {turn}, "action": {"finish"}}); res.StatusCode != 303 {
		t.Fatal(res.StatusCode)
	}
	if _, page, _ := get(t, ts, path); !strings.Contains(page, "Arland") || !strings.Contains(page, "2 guesses") || strings.Contains(page, `name="guess"`) {
		t.Fatal("missing answer sheet")
	}
	path = start("batch")
	id = strings.TrimPrefix(path, "/games/")
	for n := 0; n < 15; n++ {
		g, err := e.Game(id)
		if err != nil {
			t.Fatal(err)
		}
		_, page, _ = get(t, ts, path)
		if g.Copying() != (n < 5) || strings.Contains(page, `class="copy-key"`) != (n < 5) {
			t.Fatal("wrong phase", n)
		}
		i := g.Current()
		answer := g.Items[i].Answers[0]
		if n >= 5 && strings.Contains(page, answer) {
			t.Fatal("leaked recall answer")
		}
		if err := e.PlayGame(id, g.Turn, "guess", i, answer); err != nil {
			t.Fatal(err)
		}
	}
	if _, page, _ := get(t, ts, path); !strings.Contains(page, "5 / 5") || !strings.Contains(page, "Best 10") {
		t.Fatal("missing streak or score")
	}
}
