package engine_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/backup"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/store"
)

func fileBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func history(t *testing.T, e *engine.Engine) []byte {
	t.Helper()
	var b bytes.Buffer
	if _, err := backup.ExportJSONL(e.DB, &b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestFullRecovery(t *testing.T) {
	source, copies := t.TempDir(), t.TempDir()
	e := openAt(t, source)
	if _, err := e.SetConfig("me", map[string]any{"memory.desired_retention": 0.85, "timezone": "UTC"}, false); err != nil {
		t.Fatal(err)
	}
	b := wordBatch()
	b.Kinds[0].Templates["recall"].Concepts[0].ID = "words.colors"
	c := presentWord(t, e, b)
	answerRight(t, e, c)
	first := onlyEvent(t, e, ledger.Answered)
	decision(t, first)
	bad := review(t, e, c.View.CardID, first.Time().Add(time.Hour), 1)
	if err := e.Void("me", bad.ID, "correction"); err != nil {
		t.Fatal(err)
	}
	b.Kinds[0].Templates["recall"].Concepts[0].ID = "words.sky"
	if _, err := e.ApplyBatch("agent:helper", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	if err := e.Steer("me", "words.colors", "more"); err != nil {
		t.Fatal(err)
	}
	installAll(t, e)
	offer, err := e.ThreadOffer()
	if err != nil || offer == nil {
		t.Fatal(offer, err)
	}
	thread, err := e.AnswerOffer("me", offer.Key, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.StepThread("me", thread.ID, "read"); err != nil {
		t.Fatal(err)
	}
	n, err := e.Cat.Note(e.DB, "demo:circle")
	if err != nil {
		t.Fatal(err)
	}
	image, err := e.PackImage("demo", n.PackRevision, "assets/circle.svg")
	if err != nil {
		t.Fatal(err)
	}
	_, active, err := e.CreateToken("script:report", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	tok, revoked, err := e.CreateToken("script:former", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.RevokeToken(tok.ID); err != nil {
		t.Fatal(err)
	}
	before, events := dump(t, e), history(t, e)
	if before["d_card_memory"] == "" || before["d_concept"] == "" || before["d_config"] == "" {
		t.Fatal("empty recovery fixture")
	}
	check := func(t *testing.T, got *engine.Engine) {
		t.Helper()
		if resumed, err := got.Thread(thread.ID); err != nil || resumed.State != "reading" || !strings.Contains(resumed.Reading, "243 Earth days") {
			t.Fatalf("reading lost: %+v %v", resumed, err)
		}
		if !bytes.Equal(history(t, got), events) {
			t.Fatal("ledger changed (including voided events or original decisions)")
		}
		after := dump(t, got)
		for table, want := range before {
			if after[table] != want {
				t.Errorf("%s differs", table)
			}
		}
		if b, err := got.PackImage("demo", n.PackRevision, "assets/circle.svg"); err != nil || !bytes.Equal(b, image) {
			t.Errorf("restored image mismatch: %v", err)
		}
		if a, err := got.Authenticate(active); err != nil || !a.Has("read") {
			t.Errorf("active token lost: %v", err)
		}
		if _, err := got.Authenticate(revoked); err == nil {
			t.Error("revoked token accepted")
		}
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = openAt(t, source)
	check(t, e)
	if err := e.Runner.Rebuild(); err != nil {
		t.Fatal(err)
	}
	check(t, e)
	daily, err := backup.Snapshot(e.DB, copies, e.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a later release. This binary must refuse the upgraded DB,
	// but its pre-upgrade snapshot should work just like a daily backup.
	ms, err := store.CoreMigrations()
	if err != nil {
		t.Fatal(err)
	}
	ms = append(ms, store.Migration{Owner: "core", Version: ms[len(ms)-1].Version + 1, Name: "future.sql", SQL: `CREATE TABLE future(id INTEGER)`})
	if _, err := store.Migrate(e.DB, ms, copies); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if newer, err := engine.Open(source); err == nil {
		newer.Close()
		t.Fatal("opened newer schema")
	} else if !strings.Contains(err.Error(), "unsupported schema") {
		t.Fatal(err)
	}
	if err := os.RemoveAll(source); err != nil {
		t.Fatal(err)
	}
	rollback, err := filepath.Glob(filepath.Join(copies, "pre-migrate-*.db"))
	if err != nil || len(rollback) != 1 {
		t.Fatalf("rollback snapshot: %v, %v", rollback, err)
	}
	for name, path := range map[string]string{"daily": daily, "rollback": rollback[0]} {
		t.Run(name, func(t *testing.T) {
			original := fileBytes(t, path)
			dest := filepath.Join(t.TempDir(), "recovered instance")
			if err := engine.Restore(path, dest); err != nil {
				t.Fatal(err)
			}
			got := openAt(t, dest)
			check(t, got)
			if err := got.RebuildCatalog(); err != nil {
				t.Fatal(err)
			}
			check(t, got)
			if !bytes.Equal(original, fileBytes(t, path)) {
				t.Error("restore changed the source snapshot")
			}
		})
	}
}

func TestRestoreRefusesBadInput(t *testing.T) {
	e := openAt(t, t.TempDir())
	installAll(t, e)
	file, err := backup.Manual(e.DB, t.TempDir(), e.Now())
	if err != nil {
		t.Fatal(err)
	}
	good := fileBytes(t, file)
	for _, tc := range []struct{ name, sql, want string }{
		{"empty", "", "nonempty"}, {"truncated", "", "check snapshot"}, {"jsonl", "", "check snapshot"},
		{"sidecar", "", "sidecar"},
		{"wrong format", `PRAGMA application_id=0`, "not a supported"},
		{"newer", `INSERT INTO schema_migrations VALUES ('core',9999,'future.sql',0)`, "unsupported schema"},
		{"foreign key", `PRAGMA foreign_keys=OFF; DELETE FROM note`, "foreign keys"},
		{"damaged image", `DROP TRIGGER pack_blob_no_update; UPDATE pack_blob SET data=x'00'`, "checksum mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, app.DBFile)
			content := good
			switch tc.name {
			case "empty":
				content = nil
			case "truncated":
				content = good[:len(good)/2]
			case "jsonl":
				content = history(t, e)
			case "sidecar":
				writePackFile(t, dir, app.DBFile+"-wal", "wal")
			}
			if err := os.WriteFile(src, content, 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.sql != "" {
				db, err := store.Open(src)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(tc.sql); err != nil {
					db.Close()
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			parent := t.TempDir()
			if err := engine.Restore(src, filepath.Join(parent, "target")); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
			if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
				t.Fatalf("partial restore: %v, %v", entries, err)
			}
		})
	}
}
