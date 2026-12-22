package server_test

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/ledger"
)

func TestChainPage(t *testing.T) {
	e, ts := setup(t)
	if _, page, _ := get(t, ts, "/games"); strings.Contains(page, "Border chain") {
		t.Fatal("offered without borders")
	}
	if res := post(t, ts, "/chain", nil); res.Header.Get("Location") != "/games" {
		t.Fatal("started without borders")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../examples/packs/demo")); err != nil {
		t.Fatal(err)
	}
	// Four in a row, so the two in the middle are always the answer.
	const places = `[
 {"name":"Ant","lat":-0.5,"lon":0.5,"borders":["Bee"],"shape":"M0 0L1 0L1 1Z","box":[0,0,1,1]},
 {"name":"Bee","lat":-0.5,"lon":1.5,"borders":["Ant","Cat"],"shape":"M1 0L2 0L2 1Z","box":[1,0,2,1]},
 {"name":"Cat","lat":-0.5,"lon":2.5,"borders":["Bee","Dog"],"shape":"M2 0L3 0L3 1Z","box":[2,0,3,1]},
 {"name":"Dog","lat":-0.5,"lon":3.5,"borders":["Cat"],"shape":"M3 0L4 0L4 1Z","box":[3,0,4,1]}]`
	for file, body := range map[string]string{"outline-world.svg": "<svg/>", "outline-places.json": places} {
		if err := os.WriteFile(filepath.Join(dir, "assets", file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.InstallPack(dir, "me"); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	for _, path := range []string{"/", "/games"} {
		if _, page, _ := get(t, ts, path); !strings.Contains(page, `action="/chain"`) {
			t.Fatal("no launcher on", path)
		}
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("browsing started a chain")
	}
	path := post(t, ts, "/chain", nil).Header.Get("Location")
	id := strings.TrimPrefix(path, "/chain/")
	c, err := e.Chain(id)
	if err != nil {
		t.Fatal(err)
	}
	first, second := "Bee", "Cat"
	if c.From == "Dog" {
		first, second = second, first
	}
	guess := func(name string) (string, string) {
		t.Helper()
		c, err := e.Chain(id)
		if err != nil {
			t.Fatal(err)
		}
		to := post(t, ts, path, url.Values{"turn": {c.Progress.Turn}, "action": {"guess"}, "guess": {name}}).Header.Get("Location")
		_, page, _ := get(t, ts, to)
		return to, page
	}
	code, page, _ := get(t, ts, path)
	if code != 200 || !strings.Contains(page, "5 tries left") || strings.Contains(page, "<title>"+first) || strings.Contains(page, "ZgotmplZ") {
		t.Fatal("missing game, or the map shows the answer", code)
	}
	if to, page := guess("nowhere"); to != path+"?notice=place" || !strings.Contains(page, "No try used") {
		t.Fatal(to)
	}
	if _, page := guess(second); !strings.Contains(page, second+" doesn&#39;t border "+c.From) || !strings.Contains(page, "4 tries left") {
		t.Fatal("miss not explained")
	}
	if _, page := guess(first); !strings.Contains(page, "on to "+first) {
		t.Fatal("no step")
	}
	if _, page, _ := get(t, ts, "/games"); !strings.Contains(page, `href="`+path+`">Resume`) {
		t.Fatal("no resume link")
	}
	if _, page := guess(second); !strings.Contains(page, "Shortest route!") || !strings.Contains(page, "Play again") {
		t.Fatal("not finished")
	}
	if code, _, _ := get(t, ts, "/chain/nope"); code != 404 {
		t.Fatal(code)
	}
}
