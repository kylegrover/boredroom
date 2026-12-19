package engine_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

func TestCompassOutline(t *testing.T) {
	e := open(t)
	dir := copyDemo(t)
	const places = "assets/outline-places.json"
	const index = `[
 {"name":"Circle","lat":0,"lon":-179,"aliases":["round","shared"]},
 {"name":"Hexagon","lat":0,"lon":-179,"aliases":["shared"]},
 {"name":"Triangle","lat":0,"lon":-179},
 {"name":"Square","lat":0,"lon":-179},
 {"name":"Isle","lat":0,"lon":179,"aliases":["îlet"]}]`
	writePackFile(t, dir, places, index)
	if _, _, err := e.InstallPack(dir, "me"); err == nil {
		t.Fatal("missing base map")
	}
	writePackFile(t, dir, "assets/outline-world.svg", "<svg/>")
	install := func(data string) {
		t.Helper()
		writePackFile(t, dir, places, data)
		if _, _, err := e.InstallPack(dir, "me"); err != nil {
			t.Fatal(err)
		}
	}
	install(index)
	if _, err := e.SetConfigValue("me", "games.daily_outline", "demo/shape#name-it"); err != nil {
		t.Fatal(err)
	}
	id, err := e.StartOutline("")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.Outline(id)
	if err != nil || p.Rules != "outline/v2" || p.Target.Name != p.Answers[0] {
		t.Fatal(p, err)
	}
	if _, err := e.PackImage(p.Pack, p.Revision, places); err == nil {
		t.Fatal("served private data as image")
	}
	install(strings.ReplaceAll(index, "Isle", "Island"))
	if _, err := e.RemovePack("demo", "me"); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	names, err := e.OutlineNames(p)
	if err != nil || !slices.Contains(names, "Isle") || slices.Contains(names, "Island") {
		t.Fatal(names, err)
	}
	for _, guess := range []string{"shared", "Island", "typo"} {
		if err := e.PlayOutline(id, id, "guess", guess); !errors.Is(err, engine.ErrUnknownPlace) {
			t.Fatal(guess, err)
		}
	}
	if err := e.PlayOutline(id, id, "guess", "Ilet!"); err != nil {
		t.Fatal(err)
	}
	p, err = e.Outline(id)
	if err != nil || len(p.Progress.Fixes) != 1 || p.Progress.Guesses[0] != "Ilet!" {
		t.Fatal(p, err)
	}
	fix := p.Progress.Fixes[0]
	if fix.Name != "Isle" || fix.Direction != "E" || fix.KM != 222 {
		t.Fatal(fix)
	}
	if err := e.PlayOutline(id, p.Progress.Turn, "guess", "Isle"); !errors.Is(err, engine.ErrRepeatedGuess) {
		t.Fatal(err)
	}
	if err := e.PlayOutline(id, p.Progress.Turn, "guess", p.Answers[0]); err != nil {
		t.Fatal(err)
	}
	p, err = e.Outline(id)
	if err != nil || p.Progress.End != "Solved" || p.Remaining() != 4 || p.Progress.Fixes[0] != fix || p.Progress.Fixes[1].KM != 0 {
		t.Fatal(p, err)
	}
}

func TestDailyOutline(t *testing.T) {
	e := open(t)
	if _, err := e.SetConfigValue("me", "games.daily_outline", "demo/shape#name-it"); err != nil {
		t.Fatal(err)
	}
	if p, err := e.TodayOutline(); p != nil || err != nil {
		t.Fatal("missing pack", p, err)
	}
	if _, err := e.StartOutline(""); !errors.Is(err, engine.ErrNoOutline) {
		t.Fatal(err)
	}
	installAll(t, e)
	if _, err := e.SetConfigValue("me", "timezone", "America/New_York"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 3, 4, 55, 0, 0, time.UTC)
	e.Now = func() time.Time { return now }
	id, err := e.StartOutline("")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.TodayOutline()
	if err != nil || p == nil || p.ID != id || p.Day != "2026-03-02" {
		t.Fatal(p, err)
	}
	if _, err := e.StartOutline(id); !errors.Is(err, engine.ErrGameAction) {
		t.Fatal("bonus before finish", err)
	}
	if err := e.PlayOutline(id, id, "hint", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.PlayOutline(id, id, "hint", ""); !errors.Is(err, engine.ErrGameTurn) {
		t.Fatal("duplicate hint", err)
	}
	if err := e.Void("me", id, "retry"); err == nil {
		t.Error("voided a start")
	}
	if _, err := e.AppendEvent("me", &ledger.Event{Verb: ledger.DailyStarted}); err == nil {
		t.Error("forged a start")
	}
	if _, err := e.SetConfigValue("me", "games.daily_outline", ""); err != nil {
		t.Fatal(err)
	}
	if again, err := e.StartOutline(""); err != nil || again != id {
		t.Fatal("reroll", again, err)
	}
	if _, err := e.RemovePack("demo", "me"); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PackImage(p.Pack, p.Revision, p.File); err != nil {
		t.Fatal("lost original picture", err)
	}
	for i := 0; i < 6; i++ {
		if i == 5 {
			now = now.Add(4 * time.Hour)
		}
		g, err := e.Outline(id)
		if err != nil || len(g.Progress.Guesses) != i || len(g.VisibleClues()) != 1 || g.Progress.End != "" {
			t.Fatal(g, err)
		}
		if i == 1 {
			if err := e.PlayOutline(id, g.Progress.Turn, "guess", "Wrong 0!"); !errors.Is(err, engine.ErrRepeatedGuess) {
				t.Fatal("repeat spent a guess", err)
			}
		}
		if err := e.PlayOutline(id, g.Progress.Turn, "guess", fmt.Sprintf("wrong %d", i)); err != nil {
			t.Fatal(err)
		}
		if err := e.PlayOutline(id, g.Progress.Turn, "guess", p.Answers[0]); !errors.Is(err, engine.ErrGameTurn) {
			t.Fatal("duplicate turn", err)
		}
	}
	end, err := e.Outline(id)
	if err != nil || end.Progress.End != "Out of guesses" || end.Remaining() != 0 {
		t.Fatal(end, err)
	}
	shown, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.GameShown, SessionID: id})
	if err != nil || len(shown) != 3 || shown[2].TS != now.UnixMilli() {
		t.Fatal("expected start, hint and terminal exposures", len(shown), err)
	}
	if p, err := e.TodayOutline(); p != nil || err != nil {
		t.Fatal("yesterday leaked into today", p, err)
	}
	if _, err := e.SetConfigValue("me", "games.daily_outline", "demo/shape#name-it"); err != nil {
		t.Fatal(err)
	}
	installAll(t, e)
	second, err := e.StartOutline("")
	if err != nil || second == id {
		t.Fatal(second, err)
	}
	today, err := e.TodayOutline()
	if err != nil || today.ID != second || today.File == p.File {
		t.Fatal(today, err)
	}
	if err := e.PlayOutline(second, second, "guess", today.Answers[0]); err != nil {
		t.Fatal(err)
	}
	bonus, err := e.StartOutline(second)
	if err != nil || bonus == second {
		t.Fatal(bonus, err)
	}
	if again, err := e.StartOutline(second); err != nil || again != bonus {
		t.Fatal("duplicate bonus", again, err)
	}
	recent, err := e.RecentOutlines()
	if err != nil || len(recent) != 2 || recent[0].ID != second || recent[0].Progress.End != "Solved" {
		t.Fatal(recent, err)
	}
	for _, table := range []string{"d_card_memory", "d_concept_skill"} {
		if dump(t, e)[table] != "" {
			t.Error("puzzle wrote grades", table)
		}
	}
}
