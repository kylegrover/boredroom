package engine_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
	"github.com/kylegrover/boredroom/core/store"
	"github.com/kylegrover/boredroom/plugins/fsrs"
	gofsrs "github.com/open-spaced-repetition/go-fsrs/v3"
)

// Fixture v2 holds an example of every event the engine writes, and what the
// pages that read those events showed at the time (reads.txt). Like v1 it is
// frozen: to cover a new event or version, write a v3 beside it.
const historyV2 = "testdata/history/v2"

func TestHistoryReads(t *testing.T) {
	// Times print the same wherever the tests run.
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	if *addHistory {
		writeHistoryV2(t, historyV2)
	}
	files, _ := filepath.Glob("testdata/history/v*/reads.txt")
	if len(files) == 0 {
		t.Fatal("no recorded reads")
	}
	for _, f := range files {
		want, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(t.TempDir(), "restored")
		if err := engine.Restore(filepath.Join(filepath.Dir(f), "ledger.db"), dest); err != nil {
			t.Fatal(err)
		}
		if got := reads(t, openAt(t, dest)); got != string(want) {
			t.Fatalf("%s reads differently:\n%s", f, firstDiff(string(want), got))
		}
	}
}

// Every event version the engine knows has a frozen example, and doctor
// finds nothing wrong with any of them.
func TestHistoryCoversEveryEvent(t *testing.T) {
	seen := map[string]bool{}
	dbs, _ := filepath.Glob("testdata/history/v*/ledger.db")
	for _, f := range dbs {
		r, err := engine.Doctor(f)
		if err != nil || len(r.Problems) > 0 || r.Events == 0 || r.Rows == 0 {
			t.Fatalf("%s: %+v %v", f, r, err)
		}
		dest := filepath.Join(t.TempDir(), "restored")
		if err := engine.Restore(f, dest); err != nil {
			t.Fatal(err)
		}
		evs, err := ledger.List(openAt(t, dest).DB, ledger.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range evs {
			seen[fmt.Sprintf("%s v%d", ev.Verb, ev.V)] = true
		}
	}
	for verb, versions := range engine.EventVersions {
		for _, v := range versions {
			if k := fmt.Sprintf("%s v%d", verb, v); !seen[k] {
				t.Errorf("no frozen example of %s; add a history fixture", k)
			}
		}
	}
}

// knownEvents fails a test that writes an event EventVersions doesn't list.
func knownEvents(t *testing.T) func([]*ledger.Event) {
	return func(evs []*ledger.Event) {
		for _, ev := range evs {
			if v, ours := engine.EventVersions[ev.Verb]; !slices.Contains(v, ev.V) && (ours || !strings.HasPrefix(ev.Verb, "x.")) {
				t.Errorf("%s version %d is missing from EventVersions", ev.Verb, ev.V)
			}
		}
	}
}

// reads is what the pages show for a history, at a fixed time.
func reads(t *testing.T, e *engine.Engine) string {
	t.Helper()
	at := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return at }
	var sb strings.Builder
	add := func(name string, v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(name, err)
		}
		b, err := json.MarshalIndent(v, "", " ")
		if err != nil {
			t.Fatal(name, err)
		}
		fmt.Fprintf(&sb, "== %s\n%s\n", name, b)
	}
	boards, err := e.Boards()
	add("boards", boards, err)
	world, err := e.World()
	add("world", world, err)
	saved, err := e.Saved(50)
	add("saved", saved, err)
	intakes, err := e.Intakes()
	add("intakes", intakes, err)
	sum, err := e.LearnerSummary()
	add("summary", sum, err)
	_, _, best, err := e.HigherReady()
	add("higher best", best, err)
	evs, err := ledger.List(e.DB, ledger.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		var v any
		err = nil
		switch ev.Verb {
		case ledger.GameStarted:
			v, err = e.Game(ev.ID)
		case ledger.DailyStarted:
			v, err = e.Outline(ev.ID)
		case engine.ChainStarted:
			v, err = e.Chain(ev.ID)
		case engine.HigherStarted:
			v, err = e.Higher(ev.ID)
		case ledger.ThreadStarted:
			v, err = e.Thread(ev.ID)
		case ledger.Drafted:
			v, err = e.Proposal(ev.ID)
		case ledger.SessionStart:
			v, err = e.RoundMisses(ev.SessionID)
		default:
			continue
		}
		add(ev.Verb+" "+ev.ID, v, err)
	}
	return sb.String()
}

func writeHistoryV2(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(dir); err == nil {
		t.Logf("%s exists; not overwriting", dir)
		return
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	e := openAt(t, t.TempDir())
	pack := copyDemo(t)
	writePackFile(t, pack, "assets/outline-world.svg", "<svg/>")
	writePackFile(t, pack, "assets/outline-places.json", chainIndex("Ant", "Bee", "Cat", "Dog", "Elk", "Fox"))
	_, _, err := e.InstallPack(pack, "me")
	must(err)
	_, err = e.ApplyBatch("me", "agent:test", numberBatch(12, 10))
	must(err)
	words := wordBatch()
	tmpl := words.Kinds[0].Templates["recall"]
	tmpl.GameDeck = "Colors"
	words.Kinds[0].Templates["recall"] = tmpl
	_, err = e.ApplyBatch("me", "agent:helper", words)
	must(err)
	_, err = e.ApplyBatch("me", "me", catalog.NoteBatch{Notes: []catalog.NoteIn{
		{Key: "a-link", Kind: "me/link", Fields: map[string]any{"title": "A page", "url": "https://example.com/", "topic": "me.links"}}}})
	must(err)
	for k, v := range map[string]string{"games.daily_outline": "demo/shape#name-it", "games.higher_lower": "test/lake#size", "session.size": "40", "session.new_per_day": "40"} {
		_, err = e.SetConfigValue("me", k, v)
		must(err)
	}
	must(e.Steer("me", "demo.planets", "more"))
	must(e.Assert("me", "demo.shapes", "some"))
	weights := gofsrs.DefaultWeights()
	weights[3] = 8.5
	must(e.Runner.Write(func(tx *model.Tx) error {
		ev := &ledger.Event{Actor: "system", Verb: ledger.ParamsSet, TS: e.Now().UnixMilli()}
		ev.SetData(fsrs.Params{Model: "fsrs", Weights: weights[:]})
		return tx.Emit(ev)
	}))

	// Threads come first: the round would use up their questions.
	for _, action := range []string{"finish", "save"} {
		q, err := e.ThreadOffer()
		must(err)
		if q == nil {
			break
		}
		th, err := e.AnswerOffer("me", q.Key, "", true)
		must(err)
		if action == "finish" {
			_, err = e.StepThread("me", th.ID, "read")
			must(err)
		}
		_, err = e.StepThread("me", th.ID, action)
		must(err)
	}

	// One long round that uses each action where the card allows it.
	did := map[string]bool{}
	s, err := e.StartSession("me", true, "test")
	must(err)
	for range 60 {
		c, err := e.Advance("me", s.ID)
		must(err)
		if c == nil {
			break
		}
		try := func(name string, a engine.Action) bool {
			if did[name] {
				return false
			}
			out, err := e.Respond("me", s.ID, c.Session.AttemptID, a)
			if err != nil {
				return false
			}
			did[name] = true
			return out.Resolved
		}
		must(e.Comment("me", s.ID, c.Session.AttemptID, "fixture comment"))
		try("save", engine.Action{Kind: "save"})
		try("easy", engine.Action{Kind: "rate", Rating: "too_easy"})
		if c.View.Exercise == "read" {
			try("open", engine.Action{Kind: "open"})
		}
		if try("finish", engine.Action{Kind: "finish"}) || try("wrong", engine.Action{Kind: "answer", Response: exercise.Response{Value: "definitely wrong"}}) ||
			try("reveal", engine.Action{Kind: "reveal"}) || try("know", engine.Action{Kind: "know"}) || try("skip", engine.Action{Kind: "skip"}) {
			continue
		}
		answerRight(t, e, c)
	}
	must(e.Void("me", lastAnswered(t, e), "fixture: misclick"))

	id, err := e.StartGame("helper/word#recall", "sprint")
	must(err)
	g, err := e.Game(id)
	must(err)
	must(e.PlayGame(id, g.Turn, "guess", 0, "blue"))
	if g, err = e.Game(id); err == nil && g.End == "" {
		must(e.PlayGame(id, g.Turn, "finish", 0, ""))
	}

	id, err = e.StartOutline("")
	must(err)
	must(e.PlayOutline(id, id, "guess", "nothing like it"))

	id, err = e.StartChain()
	must(err)
	c, err := e.Chain(id)
	must(err)
	must(e.PlayChain(id, c.Progress.Turn, "hint", ""))

	id, err = e.StartHigher()
	must(err)
	for range 5 {
		h, err := e.Higher(id)
		must(err)
		if h.Progress.End != "" {
			break
		}
		must(e.PlayHigher(id, h.Progress.Turn, "higher"))
	}

	must(e.InstallIntake([]byte(`{"id":"sample","subject":"Sample","sections":[{"title":"Start","questions":[{"id":"goal","prompt":"What for?"}]}]}`)))
	in, err := e.Intakes()
	must(err)
	must(e.SaveIntake("sample", in["sample"].Revision, "next", map[string][]string{"goal": {"fun"}}))

	for i, actions := range [][]string{{"reject"}, {"accept", "withdraw"}, {"accept"}} {
		p, err := e.SubmitDraft("agent:tutor", draftNotes(fmt.Sprintf("draft-%d", i)))
		must(err)
		for _, a := range actions {
			_, err = e.ReviewDraft("me", p.ID, a)
			must(err)
		}
	}

	// Map games: the old summary with and without a list of places found,
	// one that was voided, and both games as they are saved now.
	all, err := e.Boards()
	must(err)
	b, err := e.Board(all[0].Slug)
	must(err)
	var ids []string
	for _, p := range b.Places {
		ids = append(ids, p.ID)
	}
	n := len(ids)
	for _, d := range []map[string]any{
		{"found": n - 1, "missed": ids[:1]},
		{"found": 1, "got": ids[1:2], "missed": append(slices.Clone(ids[:1]), ids[2:]...), "mode": "erase", "wrong": 2},
		{"found": n, "missed": nil, "seconds": 1},
	} {
		if d["seconds"] == nil {
			d["seconds"] = 40
		}
		d["board"], d["title"], d["total"], d["gave_up"] = b.Slug, b.Title, n, d["found"] != n
		ev := &ledger.Event{Actor: "me", Verb: engine.BoardFinished, TS: e.Now().UnixMilli()}
		ev.SetData(d)
		must(ledger.Append(e.DB, ev))
		if d["found"] == n {
			must(e.Void("me", ev.ID, "fixture: not really"))
		}
	}
	_, err = e.FinishBoard("me", engine.BoardRun{Run: ledger.NewID(), Board: b.Slug, Mode: engine.BoardName, Places: ids, Seconds: 30, GaveUp: true,
		Turns: []engine.BoardTurn{{Do: "name", Place: ids[0], Text: "x"}, {Do: "guess", Text: "nowhere"}, {Do: "point", Place: ids[1]}}})
	must(err)
	_, err = e.FinishBoard("me", engine.BoardRun{Run: ledger.NewID(), Board: b.Slug, Mode: engine.BoardErase, Places: ids, Seconds: 30, GaveUp: true,
		Turns: []engine.BoardTurn{{Do: "skip", Place: ids[1]}, {Do: "pick", Place: ids[0], Got: ids[1]}, {Do: "pick", Place: ids[0], Got: ids[0]}}})
	must(err)

	must(e.RetireNote("me", "me:a-link"))
	want, seen := projections(t, e), reads(t, e)
	must(os.MkdirAll(dir, 0o750))
	must(store.WriteSnapshot(e.DB, filepath.Join(dir, "ledger.db")))
	must(os.WriteFile(filepath.Join(dir, "projections.txt"), []byte(want), 0o640))
	must(os.WriteFile(filepath.Join(dir, "reads.txt"), []byte(seen), 0o640))
	t.Logf("wrote %s after %v", dir, did)
}
