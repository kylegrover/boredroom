package server_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/ledger"
)

func TestOutlinePage(t *testing.T) {
	e, ts := setup(t)
	if _, page, _ := get(t, ts, "/games"); strings.Contains(page, "Name that outline") {
		t.Fatal("unexpected puzzle without opt-in")
	}
	if _, err := e.SetConfigValue("me", "games.daily_outline", "demo/shape#name-it"); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	for _, path := range []string{"/", "/games"} {
		code, page, _ := get(t, ts, path)
		// The full-width banner must not split the two-column poster grid.
		if thread := strings.Index(page, `action="/thread"`); path == "/" && thread >= 0 && strings.Index(page, `action="/daily"`) > thread {
			t.Fatal("daily banner interrupts the question and round panels")
		}
		if code != 200 || !strings.Contains(page, `action="/daily"`) {
			t.Fatal("launcher", path, code)
		}
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("preview started the game")
	}
	res := post(t, ts, "/daily", nil)
	path := res.Header.Get("Location")
	if res.StatusCode != 303 || !strings.HasPrefix(path, "/daily/") {
		t.Fatal(path, res.StatusCode)
	}
	id := strings.TrimPrefix(path, "/daily/")
	p, err := e.Outline(id)
	if err != nil {
		t.Fatal(err)
	}
	before, _ = ledger.LastID(e.DB)
	if code, page, _ := get(t, ts, path); code != 200 || !strings.Contains(page, "6 guesses left") || strings.Contains(page, p.File) || strings.Contains(page, p.Answers[0]+"</h1>") || strings.Contains(page, p.Clues[0]) {
		t.Fatal("leaked answer or missing game", code)
	}
	if code, body, h := get(t, ts, path+"/picture"); code != 200 || body == "" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("picture", code)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("read wrote history")
	}
	if res := post(t, ts, path, url.Values{"turn": {id}, "action": {"hint"}}); res.StatusCode != 303 {
		t.Fatal(res.StatusCode)
	}
	if _, page, _ := get(t, ts, path); !strings.Contains(page, p.Clues[0]) {
		t.Fatal("hint not shown")
	}
	g, err := e.Outline(id)
	if err != nil {
		t.Fatal(err)
	}
	if res := post(t, ts, path, url.Values{"turn": {g.Progress.Turn}, "action": {"reveal"}}); res.StatusCode != 303 {
		t.Fatal(res.StatusCode)
	}
	if _, page, _ := get(t, ts, path); !strings.Contains(page, p.Answers[0]+"</h1>") || !strings.Contains(page, "Play another outline") || strings.Contains(page, `name="guess"`) {
		t.Fatal("missing result")
	}
}
