package engine_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/store"
)

// History fixtures are frozen instances made by an older build. Each one is a
// standalone database snapshot plus the projections it rebuilt into when it
// was made. Every later build must restore the snapshot and rebuild exactly
// the same catalog, memory, skill and interest state from its ledger: new
// validation, formats or model code may never make old history unreadable or
// silently change what it means.
//
// Never regenerate an existing fixture to make a test pass. When behaviour is
// meant to change, add a new numbered fixture with -history.add and explain
// the intended differences against the old one in the commit.
var addHistory = flag.Bool("history.add", false, "write the next history fixture if it doesn't exist")

const historyFixture = "testdata/history/v1"

func TestHistoryFixturesRebuild(t *testing.T) {
	if *addHistory {
		writeHistoryFixture(t, historyFixture)
	}
	dirs, _ := filepath.Glob("testdata/history/v*")
	if len(dirs) == 0 {
		t.Fatal("no history fixtures; run go test ./core/engine -run History -history.add")
	}
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join(dir, "projections.txt"))
			if err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(t.TempDir(), "restored")
			if err := engine.Restore(filepath.Join(dir, "ledger.db"), dest); err != nil {
				t.Fatalf("restore: %v", err)
			}
			e := openAt(t, dest)
			if got := projections(t, e); got != string(want) {
				t.Fatalf("history %s rebuilt differently:\n%s", dir, firstDiff(string(want), got))
			}
			// Rebuilding again from the restored ledger is stable too.
			if err := e.RebuildCatalog(); err != nil {
				t.Fatal(err)
			}
			if got := projections(t, e); got != string(want) {
				t.Fatalf("second rebuild of %s differs:\n%s", dir, firstDiff(string(want), got))
			}
		})
	}
}

// writeHistoryFixture records a varied, deterministic stretch of use: a pack
// with images, several exercise types and outcomes, a hint-free miss, a
// voided answer, a rating, a steer, a comment, a game, an agent batch, a
// config change, and a pack update that retires a note.
func writeHistoryFixture(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(dir); err == nil {
		t.Logf("%s exists; not overwriting", dir)
		return
	}
	data := t.TempDir()
	e := openAt(t, data)
	clock := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { clock = clock.Add(7 * time.Second); return clock }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	packDir := t.TempDir()
	must(os.CopyFS(packDir, os.DirFS(demoPack)))
	_, _, err := e.InstallPack(packDir, "me")
	must(err)
	b := wordBatch()
	tmpl := b.Kinds[0].Templates["recall"]
	tmpl.GameDeck, tmpl.GameAliases = "Colors", "azure"
	b.Kinds[0].Templates["recall"] = tmpl
	_, err = e.ApplyBatch("me", "agent:helper", b)
	must(err)
	_, err = e.SetConfig("me", map[string]any{"session.size": 6.0}, false)
	must(err)

	round := func(day int, wrongAt map[int]bool) {
		t.Helper()
		s, err := e.StartSession("me", true, "test")
		must(err)
		for i := 0; ; i++ {
			c, err := e.Advance("me", s.ID)
			must(err)
			if c == nil {
				return
			}
			switch {
			case wrongAt[i] && (c.View.Exercise == "typed" || c.View.Exercise == "cloze"):
				_, err = e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: "definitely wrong"}})
				must(err)
			case wrongAt[i]:
				_, err = e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "reveal"})
				if err != nil {
					_, err = e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "skip"})
				}
				must(err)
			case i == 2 && day == 0:
				_, err = e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "rate", Rating: "too_easy"})
				must(err)
				must(e.Comment("me", s.ID, c.Session.AttemptID, "fixture comment"))
				answerRight(t, e, c)
			default:
				answerRight(t, e, c)
			}
		}
	}
	round(0, map[int]bool{1: true})
	clock = clock.Add(26 * time.Hour)
	round(1, map[int]bool{3: true})

	evs := lastAnswered(t, e)
	must(e.Void("me", evs, "fixture: misclick"))

	id, err := e.StartGame("helper/word#recall", "batch")
	must(err)
	for _, v := range []string{"blue", "azure", "azure"} {
		g, err := e.Game(id)
		must(err)
		if g.End != "" {
			break
		}
		must(e.PlayGame(id, g.Turn, "guess", 0, v))
	}

	clock = clock.Add(72 * time.Hour)
	notes, err := os.ReadFile(filepath.Join(packDir, "notes.jsonl"))
	must(err)
	lines := strings.Split(strings.TrimSpace(string(notes)), "\n")
	must(os.WriteFile(filepath.Join(packDir, "notes.jsonl"), []byte(strings.Join(lines[1:], "\n")+"\n"), 0o600))
	_, _, err = e.InstallPackWith(packDir, "me", engine.InstallOptions{AllowRetire: true})
	must(err)
	round(4, map[int]bool{0: true})

	want := projections(t, e)
	must(os.MkdirAll(dir, 0o750))
	must(store.WriteSnapshot(e.DB, filepath.Join(dir, "ledger.db")))
	must(os.WriteFile(filepath.Join(dir, "projections.txt"), []byte(want), 0o640))
	t.Logf("wrote %s", dir)
}

// projections is every rebuilt table in a stable text form. It leaves out
// the ledger itself and bookkeeping such as model_state.
func projections(t *testing.T, e *engine.Engine) string {
	t.Helper()
	d := dump(t, e)
	keys := make([]string, 0, len(d))
	for k := range d {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var sb strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&sb, "== %s\n%s\n", k, d[k])
	}
	return sb.String()
}

func firstDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return fmt.Sprintf("line %d\nwant: %.300s\n got: %.300s", i+1, a, b)
		}
	}
	return "(no line differs)"
}

func lastAnswered(t *testing.T, e *engine.Engine) string {
	t.Helper()
	var id string
	if err := e.DB.QueryRow(`SELECT id FROM event WHERE verb='answered' ORDER BY id DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// The end-of-round recap lists wrong answers and reveals with the asked
// question and the right answer, and leaves out right answers.
func TestRoundMisses(t *testing.T) {
	e := open(t)
	installAll(t, e)
	s, err := e.StartSession("me", true, "test")
	if err != nil {
		t.Fatal(err)
	}
	var wrong, revealed, right int
	for i := 0; i < 12; i++ {
		c, err := e.Advance("me", s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c == nil {
			break
		}
		switch {
		// The deal is random: miss the first typed card wherever it lands.
		case c.View.Exercise == "typed" && wrong == 0:
			if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: "definitely wrong"}}); err != nil {
				t.Fatal(err)
			}
			wrong++
		case right == 0 || i%3 == 0:
			answerRight(t, e, c)
			right++
		default:
			if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "reveal"}); err != nil {
				if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "skip"}); err != nil {
					t.Fatal(err)
				}
				continue
			}
			revealed++
		}
	}
	m, err := e.RoundMisses(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if right == 0 || wrong == 0 || len(m) != wrong+revealed {
		t.Fatalf("right %d wrong %d revealed %d, recap %d: %+v", right, wrong, revealed, len(m), m)
	}
	var given int
	for _, x := range m {
		if x.Prompt == "" || x.Expected == "" {
			t.Fatalf("recap item lacks a prompt or answer: %+v", x)
		}
		if x.Given == "definitely wrong" {
			given++
		}
	}
	if given != wrong {
		t.Fatalf("want %d typed misses with the given answer, got %d", wrong, given)
	}
}
