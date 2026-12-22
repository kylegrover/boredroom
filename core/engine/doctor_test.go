package engine_test

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/store"
)

func snapshotOf(t *testing.T, e *engine.Engine) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.db")
	if err := store.WriteSnapshot(e.DB, path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDoctorFindsTrouble(t *testing.T) {
	for name, c := range map[string]struct {
		harm func(e *engine.Engine) error
		want string
	}{
		"nothing": {func(e *engine.Engine) error { return nil }, ""},
		"changed projection": {func(e *engine.Engine) error {
			_, err := e.DB.Exec(`UPDATE d_card_memory SET stability=stability+1`)
			return err
		}, "d_card_memory rebuilds differently"},
		"lost card": {func(e *engine.Engine) error {
			return ledger.Append(e.DB, &ledger.Event{Actor: "me", Verb: ledger.Skipped, CardID: "demo:gone#card"})
		}, "demo:gone#card"},
		"future version": {func(e *engine.Engine) error {
			return ledger.Append(e.DB, &ledger.Event{Actor: "me", Verb: engine.BoardFinished, V: 9})
		}, "can't read 1 x.board.finished events (version 9)"},
	} {
		t.Run(name, func(t *testing.T) {
			e := open(t)
			installAll(t, e)
			if _, err := e.ApplyBatch("me", "agent:helper", wordBatch()); err != nil {
				t.Fatal(err)
			}
			s, err := e.StartSessionWith("me", engine.StartOptions{Extra: true, Topic: wordBatch().Kinds[0].Templates["recall"].Concepts[0].ID})
			if err != nil {
				t.Fatal(err)
			}
			c2, err := e.Advance("me", s.ID)
			if err != nil || c2 == nil {
				t.Fatal(c2, err)
			}
			answerRight(t, e, c2)
			if err := c.harm(e); err != nil {
				t.Fatal(err)
			}
			path := snapshotOf(t, e)
			before := fileBytes(t, path)
			r, err := engine.Doctor(path)
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(r.Problems, "\n")
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Fatalf("problems %q, want %q", got, c.want)
			}
			if string(before) != string(fileBytes(t, path)) {
				t.Fatal("doctor changed the snapshot")
			}
		})
	}
}

// A kind that was accepted once stays readable after the rules tighten, and
// a payload with fields this build doesn't know still matches its checksum.
func TestReplayIgnoresTodaysAuthoringRules(t *testing.T) {
	e := open(t)
	if _, err := e.ApplyBatch("me", "agent:helper", wordBatch()); err != nil {
		t.Fatal(err)
	}
	ev := onlyEvent(t, e, ledger.Proposed)
	old := strings.Replace(string(ev.Data), `"version":1`, `"version":0`, 1)
	if old == string(ev.Data) {
		t.Fatal("nothing to make invalid")
	}
	bad := wordBatch()
	bad.Kinds[0].Version = 0
	if _, err := e.ApplyBatch("me", "agent:helper", bad); err == nil {
		t.Fatal("published a kind today's rules refuse")
	}
	f := open(t)
	if err := ledger.Append(f.DB, &ledger.Event{Actor: "me", Verb: ledger.Proposed, Data: []byte(old)}); err != nil {
		t.Fatal(err)
	}
	if err := f.RebuildCatalog(); err != nil {
		t.Fatal("old batch no longer replays:", err)
	}
	if !f.HasContent() {
		t.Fatal("old batch replayed without its cards")
	}

	// The same for a pack whose stored revision has a field unknown here.
	p := open(t)
	installAll(t, p)
	var d struct {
		Kind     string          `json:"kind"`
		Hash     string          `json:"hash"`
		Batch    json.RawMessage `json:"batch"`
		Manifest json.RawMessage `json:"manifest"`
		Assets   json.RawMessage `json:"assets"`
	}
	pe := onlyEvent(t, p, ledger.Proposed)
	if err := pe.DataInto(&d); err != nil {
		t.Fatal(err)
	}
	d.Batch = json.RawMessage(strings.Replace(string(d.Batch), "{", `{"later":true,`, 1))
	raw, err := json.Marshal(struct{ Manifest, Batch, Assets json.RawMessage }{d.Manifest, d.Batch, d.Assets})
	if err != nil {
		t.Fatal(err)
	}
	d.Hash = fmt.Sprintf("%x", sha256.Sum256(raw))
	next := &ledger.Event{Actor: "me", Verb: ledger.Proposed, V: 2}
	next.SetData(d)
	if err := ledger.Append(p.DB, next); err != nil {
		t.Fatal(err)
	}
	if err := p.RebuildCatalog(); err != nil {
		t.Fatal("a revision with an unknown field no longer replays:", err)
	}
}

func TestPackUpdateCannotSilentlyDropCards(t *testing.T) {
	e := open(t)
	dir := copyDemo(t)
	if _, _, err := e.InstallPack(dir, "me"); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "kinds", "*.yaml"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "\n  locate:") {
			if err := os.WriteFile(f, []byte(strings.Replace(string(b), "\n  locate:", "\n  find:", 1)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	before := dump(t, e)
	if _, _, err := e.InstallPack(dir, "me"); !errors.Is(err, engine.ErrWouldRetire) || !strings.Contains(err.Error(), "#locate") {
		t.Fatal("renaming a template quietly retired its cards:", err)
	}
	if after := dump(t, e); after["card"] != before["card"] {
		t.Fatal("a refused import changed cards")
	}
	if _, _, err := e.InstallPackWith(dir, "me", engine.InstallOptions{AllowRetire: true}); err != nil {
		t.Fatal(err)
	}
}
