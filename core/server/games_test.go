package server_test

import (
	"io"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/session"
)

// Two decks side by side suggest two different games.
func TestArcadeTilesVary(t *testing.T) {
	e, ts := setup(t)
	b := boardBatch()
	k := &b.Kinds[0]
	for id, title := range map[string]string{"name": "Names", "again": "Names again"} {
		k.Templates[id] = catalog.TemplateSpec{GameDeck: title, Exercise: "typed", Prompt: "{{key}}", Answer: "{{name}}", Concepts: []catalog.ConceptRef{{ID: "test.names", Weight: 1}}}
	}
	if _, err := e.ApplyBatch("me", "agent:test", b); err != nil {
		t.Fatal(err)
	}
	_, page, _ := get(t, ts, "/")
	if strings.Count(page, `name="mode" value="sprint"`) != 1 || strings.Count(page, `name="mode" value="pairs"`) != 1 {
		t.Fatal("expected one Sprint and one Match pairs tile")
	}
}

func TestArcade(t *testing.T) {
	e, ts := setup(t)
	b := boardBatch()
	k := &b.Kinds[0]
	k.Templates["name"] = catalog.TemplateSpec{GameDeck: "Names", Exercise: "typed", Prompt: "{{key}}", Answer: "{{name}}", Concepts: []catalog.ConceptRef{{ID: "test.names", Weight: 1}}}
	if _, err := e.ApplyBatch("me", "agent:test", b); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	for _, path := range []string{"/", "/play"} {
		_, page, _ := get(t, ts, path)
		if !strings.Contains(page, "Quick games") || !strings.Contains(page, `value="test/land#name"`) || !strings.Contains(page, "Surprise me") {
			t.Fatal(path, "lacks the arcade strip")
		}
	}
	_, page, _ := get(t, ts, "/")
	// The least-played mode comes first: nothing played yet, so Sprint.
	if !strings.Contains(page, `value="sprint"`) {
		t.Fatal("expected sprint suggestion")
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("showing the arcade wrote history")
	}
	if res := post(t, ts, "/games", url.Values{"deck": {"test/land#name"}, "mode": {"sprint"}}); res.StatusCode != 303 {
		t.Fatal(res.StatusCode)
	}
	if _, page, _ = get(t, ts, "/"); !strings.Contains(page, `value="pairs"`) {
		t.Fatal("a played mode should give way to another")
	}
	seen := map[string]bool{}
	for range 40 {
		// An open round takes rounds out of the draw, so close it each time.
		if s, err := e.OpenSession(); err != nil {
			t.Fatal(err)
		} else if s != nil {
			if err := e.EndSession("me", s.ID, "test"); err != nil {
				t.Fatal(err)
			}
		}
		res := post(t, ts, "/surprise", nil)
		if res.StatusCode != 303 {
			t.Fatal("surprise", res.StatusCode)
		}
		to := res.Header.Get("Location")
		switch {
		case to == "/play", strings.HasPrefix(to, "/games/"), strings.HasPrefix(to, "/maps/") && strings.HasSuffix(to, "/erase"):
		default:
			t.Fatal("surprise went to", to)
		}
		seen[strings.SplitN(to, "/", 3)[1]] = true
		if code, _, _ := get(t, ts, to); code != 200 {
			t.Fatal(to, code)
		}
	}
	if len(seen) != 3 {
		t.Fatal("surprise should reach rounds, games and maps", seen)
	}
}

// Surprise me lands on a real question, and never throws away an open round.
func TestSurpriseRound(t *testing.T) {
	e, ts := setup(t)
	for range 100 { // the demo map can come up too
		if post(t, ts, "/surprise", nil).Header.Get("Location") == "/play" {
			break
		}
	}
	open, err := e.OpenSession()
	if err != nil || open == nil {
		t.Fatal(open, err)
	}
	if _, page, _ := get(t, ts, "/play"); !strings.Contains(page, "name=\"attempt_id\"") {
		t.Error("a surprise round should open on its first card")
	}
	for range 20 {
		post(t, ts, "/surprise", nil)
	}
	if again, _ := e.OpenSession(); again == nil || again.ID != open.ID {
		t.Error("surprise replaced a round in progress")
	}
}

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
	if res := post(t, ts, path, url.Values{"turn": {id}, "index": {"0"}, "action": {"auto"}, "guess": {"a"}}); res.StatusCode != 204 {
		t.Errorf("partial word: %d", res.StatusCode)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("a prefix recorded a guess")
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
	sprint, err := e.Game(id)
	if err != nil {
		t.Fatal(err)
	}
	if res := post(t, ts, path, url.Values{"turn": {turn}, "index": {"1"}, "action": {"auto"}, "guess": {sprint.Items[1].Answers[0]}}); res.StatusCode != 303 {
		t.Errorf("auto match: %d", res.StatusCode)
	}
	sprint, err = e.Game(id)
	if err != nil || sprint.Count() != 1 {
		t.Errorf("auto score: %v", err)
	}
	turn = sprint.Turn
	if res := post(t, ts, path, url.Values{"turn": {turn}, "action": {"finish"}}); res.StatusCode != 303 {
		t.Fatal(res.StatusCode)
	}
	if _, page, _ := get(t, ts, path); !strings.Contains(page, "Arland") || !strings.Contains(page, "2 guesses") || strings.Contains(page, `name="guess"`) {
		t.Fatal("missing answer sheet")
	}
	path = start("pairs")
	id = strings.TrimPrefix(path, "/games/")
	if code, page, _ := get(t, ts, path); code != 200 || strings.Count(page, `type="radio"`) != 10 || !strings.Contains(page, "Arland") {
		t.Fatal("expected five prompts and five answers", code)
	}
	pairs, err := e.Game(id)
	if err != nil {
		t.Fatal(err)
	}
	for pos, i := range pairs.Order {
		if pos == 1 {
			if err := e.PlayGame(id, pairs.Turn, "pair", i, "0"); err == nil {
				t.Fatal("reused a matched answer")
			}
		}
		res := post(t, ts, path, url.Values{"turn": {pairs.Turn}, "index": {strconv.Itoa(i)}, "action": {"pair"}, "guess": {strconv.Itoa(pos)}})
		if res.StatusCode != 303 {
			t.Fatal(res.StatusCode)
		}
		pairs, err = e.Game(id)
		if err != nil || pairs.Count() != pos+1 {
			t.Fatal("pair not counted", err)
		}
	}
	if _, page, _ := get(t, ts, path); !strings.Contains(page, "5 / 5 matched") || !strings.Contains(page, "Complete") || strings.Contains(page, "Two in a row") {
		t.Fatal("missing pair results")
	}
	path = start("batch")
	id = strings.TrimPrefix(path, "/games/")
	for n := 0; n < 15; n++ {
		g, err := e.Game(id)
		if err != nil {
			t.Fatal(err)
		}
		_, page, _ = get(t, ts, path)
		if n == 2 && (g.Copying() || g.Current() != 0) {
			t.Fatal("expected a recall of the first item before the third introduction")
		}
		if n == 3 && (!g.Copying() || g.Current() != 2) {
			t.Fatal("expected a new item after a successful recall")
		}
		if strings.Contains(page, `class="copy-key"`) != g.Copying() {
			t.Fatal("wrong phase", n)
		}
		i := g.Current()
		answer := g.Items[i].Answers[0]
		if !g.Copying() && strings.Contains(page, answer) {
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

// With a learn-first topic, Home and the end of a round offer the next batch.
func TestLearnFirstOffers(t *testing.T) {
	e, ts := setup(t)
	b := boardBatch()
	b.Kinds[0].Templates["name"] = catalog.TemplateSpec{GameDeck: "Names", Exercise: "typed", Prompt: "{{key}}", Answer: "{{name}}", Concepts: []catalog.ConceptRef{{ID: "test.names", Weight: 1}}}
	if _, err := e.ApplyBatch("me", "agent:test", b); err != nil {
		t.Fatal(err)
	}
	if _, page, _ := get(t, ts, "/"); strings.Contains(page, "Learn something new") {
		t.Fatal("lesson offered with no topics set")
	}
	if _, err := e.SetConfig("me", map[string]any{"session.learn_first": []any{"test.names"}}, false); err != nil {
		t.Fatal(err)
	}
	if _, page, _ := get(t, ts, "/"); strings.Count(page, "Learn something new") != 1 {
		t.Fatal("no lesson tile on Home")
	}
	res, err := ts.Client().PostForm(ts.URL+"/session", url.Values{"topic": {"test.names"}})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	page, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(page), "you’ll be asked in a moment") || !strings.Contains(string(page), "Got it") {
		t.Fatalf("the round didn't teach: %d %.300s", res.StatusCode, page)
	}
	s, err := session.Latest(e.DB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.Client().PostForm(ts.URL+"/s/"+s.ID+"/answer", url.Values{"attempt_id": {s.AttemptID}, "action": {"ack"}}); err != nil {
		t.Fatal(err)
	}
	if s, err = session.Get(e.DB, s.ID); err != nil {
		t.Fatal(err)
	}
	res, err = ts.Client().PostForm(ts.URL+"/s/"+s.ID+"/answer", url.Values{"attempt_id": {s.AttemptID}, "action": {"end"}})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if page, _ = io.ReadAll(res.Body); !strings.Contains(string(page), "Learn a few new ones: Names") || !strings.Contains(string(page), "New this round") {
		t.Fatalf("no batch offered after the round: %d %.300s", res.StatusCode, page)
	}
}
