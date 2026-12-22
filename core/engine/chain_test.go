package engine_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

// A row of places, each bordering the next, plus an island.
func chainIndex(names ...string) string {
	var rows []string
	for i, n := range names {
		var near []string
		if i > 0 {
			near = append(near, fmt.Sprintf("%q", names[i-1]))
		}
		if i+1 < len(names) {
			near = append(near, fmt.Sprintf("%q", names[i+1]))
		}
		rows = append(rows, fmt.Sprintf(`{"name":%q,"aliases":["the %s"],"lat":0,"lon":%d,"borders":[%s],"shape":"M%d 0L%d 1L%d 1Z","box":[%d,0,%d,1]}`,
			n, n, i, strings.Join(near, ","), i, i, i+1, i, i+1))
	}
	return "[" + strings.Join(append(rows, `{"name":"Isle","lat":9,"lon":9}`), ",") + "]"
}

func TestBorderChain(t *testing.T) {
	e := open(t)
	if ok, _, err := e.ChainReady(); ok || err != nil {
		t.Fatal("ready without borders", err)
	}
	if _, err := e.StartChain(); !errors.Is(err, engine.ErrNoChain) {
		t.Fatal(err)
	}
	dir := copyDemo(t)
	row := []string{"Ant", "Bee", "Cat", "Dog", "Elk", "Fox"}
	writePackFile(t, dir, "assets/outline-world.svg", "<svg/>")
	writePackFile(t, dir, "assets/outline-places.json", strings.Replace(chainIndex(row...), `"borders":["Bee"]`, `"borders":["Cat"]`, 1))
	if _, _, err := e.InstallPack(dir, "me"); err == nil {
		t.Fatal("accepted a one-sided border")
	}
	writePackFile(t, dir, "assets/outline-places.json", chainIndex(row...))
	if _, _, err := e.InstallPack(dir, "me"); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	if ok, open, err := e.ChainReady(); !ok || open != nil || err != nil {
		t.Fatal(ok, open, err)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("preview wrote history")
	}
	start := func() (*engine.Chain, []string) {
		t.Helper()
		id, err := e.StartChain()
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Chain(id)
		if err != nil {
			t.Fatal(err)
		}
		way := slices.Clone(row)
		if slices.Index(way, c.From) > slices.Index(way, c.To) {
			slices.Reverse(way)
		}
		way = way[slices.Index(way, c.From) : slices.Index(way, c.To)+1]
		if c.Shortest != len(way)-2 || c.Shortest < 2 || c.Shortest > 4 {
			t.Fatal("wrong length", c, way)
		}
		return c, way
	}
	play := func(c *engine.Chain, action, guess string, want error) *engine.Chain {
		t.Helper()
		if err := e.PlayChain(c.ID, c.Progress.Turn, action, guess); !errors.Is(err, want) {
			t.Fatal(action, guess, err)
		}
		c, err := e.Chain(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	c, way := start()
	if _, open, err := e.ChainReady(); err != nil || open == nil || open.ID != c.ID {
		t.Fatal("no resume", open, err)
	}
	// A later pack edit doesn't change a run in progress.
	writePackFile(t, dir, "assets/outline-places.json", `[{"name":"Isle","lat":9,"lon":9},{"name":"Rock","lat":8,"lon":9}]`)
	if _, _, err := e.InstallPack(dir, "me"); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := e.ChainReady(); ok || err != nil {
		t.Fatal("still ready after the borders left", err)
	}
	c = play(c, "guess", "nowhere", engine.ErrUnknownPlace)
	c = play(c, "guess", "Isle", engine.ErrUnknownPlace)
	c = play(c, "guess", way[0], engine.ErrRepeatedGuess)
	c = play(c, "back", "", engine.ErrGameAction)
	c = play(c, "guess", way[len(way)-1], nil) // not a neighbour
	if c.Remaining() != 4 || c.Current() != c.From {
		t.Fatal(c.Progress)
	}
	c = play(c, "guess", way[len(way)-1], engine.ErrRepeatedGuess)
	c = play(c, "guess", "the "+strings.ToLower(way[1]), nil)
	c = play(c, "back", "", nil)
	c = play(c, "hint", "", nil)
	if c.Current() != way[1] || c.Progress.Hints != 1 {
		t.Fatal(c.Progress)
	}
	if err := e.PlayChain(c.ID, c.ID, "guess", way[2]); !errors.Is(err, engine.ErrGameTurn) {
		t.Fatal("stale turn", err)
	}
	for _, name := range way[2 : len(way)-1] {
		c = play(c, "guess", name, nil)
	}
	// Reaching a neighbour of the goal finishes the chain.
	if !c.Solved() || !slices.Equal(c.Progress.Path, way) || c.Between() != c.Shortest {
		t.Fatal(c.Progress, way)
	}
	play(c, "guess", way[1], engine.ErrGameTurn)
	if v, err := e.ChainView(c); err != nil || !slices.Equal(v.Route, way) || len(v.Names) != len(row) {
		t.Fatal(v, err)
	}
	if err := e.Void("me", c.Progress.Turn, "retry"); err == nil {
		t.Fatal("reopened a finished chain")
	}
	if _, err := e.AppendEvent("me", &ledger.Event{Verb: engine.ChainTurn, SessionID: c.ID}); err == nil {
		t.Fatal("forged a turn")
	}
	if evs, _ := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered}); len(evs) != 0 {
		t.Fatal("a chain counted as a check")
	}

	writePackFile(t, dir, "assets/outline-places.json", chainIndex(row...))
	if _, _, err := e.InstallPack(dir, "me"); err != nil {
		t.Fatal(err)
	}
	c, _ = start()
	c = play(c, "reveal", "", nil)
	if c.Progress.End != "Route shown" || c.Solved() {
		t.Fatal(c.Progress)
	}
}
