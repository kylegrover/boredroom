package server_test

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/ledger"
)

func TestCompassPage(t *testing.T) {
	e, ts := setup(t)
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../examples/packs/demo")); err != nil {
		t.Fatal(err)
	}
	for file, body := range map[string]string{
		"outline-world.svg":   "<svg/>",
		"outline-places.json": `[{"name":"Circle","lat":0,"lon":1},{"name":"Hexagon","lat":0,"lon":1},{"name":"Square","lat":0,"lon":1},{"name":"Triangle","lat":0,"lon":1},{"name":"West","lat":0,"lon":0}]`,
	} {
		if err := os.WriteFile(filepath.Join(dir, "assets", file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.InstallPack(dir, "me"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetConfigValue("me", "games.daily_outline", "demo/shape#name-it"); err != nil {
		t.Fatal(err)
	}
	id, err := e.StartOutline("")
	if err != nil {
		t.Fatal(err)
	}
	path := "/daily/" + id
	guess := func(turn, name string) string {
		res := post(t, ts, path, url.Values{"turn": {turn}, "action": {"guess"}, "guess": {name}})
		return res.Header.Get("Location")
	}
	if guess(id, "not a place") != path+"?notice=place" || guess(id, "West") != path {
		t.Fatal("guess handling")
	}
	_, page, _ := get(t, ts, path)
	if strings.Count(page, "<option value=") != 5 || !strings.Contains(page, "111 km") || !strings.Contains(page, "heading-E") || strings.Contains(page, "outline-world.svg") {
		t.Fatal("missing compass or early map")
	}
	p, err := e.Outline(id)
	if err != nil {
		t.Fatal(err)
	}
	if guess(p.Progress.Turn, p.Answers[0]) != path {
		t.Fatal("solve")
	}
	_, page, _ = get(t, ts, path)
	if !strings.Contains(page, "outline-world.svg?rev="+p.Revision) || !strings.Contains(page, "Solved · 2/6") || strings.Contains(page, "ZgotmplZ") {
		t.Fatal("missing result map or invalid template output")
	}
}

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
