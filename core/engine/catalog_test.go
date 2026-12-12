package engine_test

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/app"
	"github.com/kylegrover/boredroom/core/backup"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

func writePackFile(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func legacyPack(t *testing.T, e *engine.Engine) string {
	t.Helper()
	dir := filepath.Join(e.DataDir, "packs", "demo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writePackFile(t, dir, "manifest.yaml", "id: demo\nversion: 1\n")
	writePackFile(t, dir, "notes.jsonl", `{"kind":"me/fact","fields":{"id":"one","text":"A fact","topic":"demo"}}`)
	ev := &ledger.Event{Actor: "me", Verb: ledger.Proposed, V: 1}
	ev.SetData(engine.ProposedData{Kind: "pack", Pack: "demo", Origin: "path", Version: "1", Hash: "e00d61a6c5a26b89"})
	if err := ledger.Append(e.DB, ev); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPackRevisionsSurviveSnapshot(t *testing.T) {
	e := openAt(t, t.TempDir())
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(demoPack)); err != nil {
		t.Fatal(err)
	}
	install := func() {
		t.Helper()
		if _, _, err := e.InstallPack(dir, "me"); err != nil {
			t.Fatal(err)
		}
	}
	install()
	writePackFile(t, dir, "manifest.yaml", "id: demo\nversion: 2\n")
	writePackFile(t, dir, "notes.jsonl", `{"kind":"demo/shape","fields":{"key":"circle","name":"Round","picture":"assets/circle.svg"}}`)
	install()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"upgraded", "retired"} {
		if phase == "retired" {
			if n, err := e.RemovePack("demo", "me"); err != nil || n != 1 {
				t.Fatalf("retired %d notes: %v", n, err)
			}
		}
		before := dump(t, e)
		dst := t.TempDir()
		file, err := backup.Snapshot(e.DB, dst, e.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(file, filepath.Join(dst, app.DBFile)); err != nil {
			t.Fatal(err)
		}
		restored := openAt(t, dst)
		if err := restored.RebuildCatalog(); err != nil {
			t.Fatalf("%s: %v", phase, err)
		}
		if !maps.Equal(before, dump(t, restored)) {
			t.Fatalf("%s: restored catalog differs", phase)
		}
		n, err := restored.Cat.Note(restored.DB, "demo:circle")
		if err != nil || n.Fields["name"] != "Round" || restored.HasContent() != (phase == "upgraded") {
			t.Fatalf("%s: unexpected restored note %+v: %v", phase, n, err)
		}
		pruned, err := restored.Cat.Note(restored.DB, "demo:square")
		if err != nil || pruned.Status != "retired" || pruned.PackRevision == "" || pruned.PackRevision == n.PackRevision {
			t.Fatalf("%s: pruned note lost its revision: %+v, %v", phase, pruned, err)
		}
		if b, err := restored.PackImage("demo", pruned.PackRevision, "assets/square.svg"); err != nil || len(b) == 0 {
			t.Fatalf("%s: missing original image: %v", phase, err)
		}
	}
}

func TestPackImportKeepsLegacyRevision(t *testing.T) {
	e := openAt(t, t.TempDir())
	dir := legacyPack(t, e)
	// A text-only v2 import, from the old installed folder itself.
	if _, _, err := e.InstallPack(dir, "me"); err != nil {
		t.Fatal(err)
	}
	installAll(t, e)
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	before := dump(t, e)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err == nil || !strings.Contains(err.Error(), "e00d61a6c5a26b89") {
		t.Fatalf("expected missing v1 revision, got %v", err)
	}
	if !maps.Equal(before, dump(t, e)) {
		t.Error("failed legacy replay changed the working catalog")
	}
}

func TestPackReplayRejectsIncompleteSnapshot(t *testing.T) {
	src := open(t)
	installAll(t, src)
	for _, problem := range []string{"ledger only", "altered batch"} {
		t.Run(problem, func(t *testing.T) {
			e := open(t)
			if _, err := e.ApplyBatch("agent:helper", "agent:helper", wordBatch()); err != nil {
				t.Fatal(err)
			}
			before := dump(t, e)
			ev := onlyEvent(t, src, ledger.Proposed)
			want := "image"
			if problem == "altered batch" {
				var d engine.ProposedData
				if err := ev.DataInto(&d); err != nil {
					t.Fatal(err)
				}
				d.Batch.Notes = nil
				ev.SetData(d)
				want = "revision checksum mismatch"
			}
			if err := ledger.Append(e.DB, ev); err != nil {
				t.Fatal(err)
			}
			if err := e.RebuildCatalog(); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected %q, got %v", want, err)
			}
			if !maps.Equal(before, dump(t, e)) {
				t.Error("failed restore changed the working catalog")
			}
		})
	}
}

func TestPackImageIntegrity(t *testing.T) {
	e := open(t)
	installAll(t, e)
	installAll(t, e)
	var count int
	if err := e.DB.QueryRow(`SELECT count(*) FROM pack_blob`).Scan(&count); err != nil || count != 4 {
		t.Fatalf("expected four distinct images, got %d: %v", count, err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(demoPack)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "assets", "circle.svg")); err != nil {
		t.Fatal(err)
	}
	writePackFile(t, dir, "assets/extra.svg", "<svg/>")
	if _, _, err := e.InstallPack(dir, "me"); err == nil || !strings.Contains(err.Error(), "circle.svg") {
		t.Fatalf("expected missing image, got %v", err)
	}
	if err := e.DB.QueryRow(`SELECT count(*) FROM pack_blob`).Scan(&count); err != nil || count != 4 {
		t.Fatalf("failed import left %d blobs: %v", count, err)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	before := dump(t, e)
	// Simulate damaged blob storage on this disposable database.
	if _, err := e.DB.Exec(`UPDATE pack_blob SET data=x'00'`); err == nil {
		t.Fatal("blobs are mutable")
	}
	if _, err := e.DB.Exec(`DROP TRIGGER pack_blob_no_update; UPDATE pack_blob SET data=x'00'`); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected damaged image, got %v", err)
	}
	if !maps.Equal(before, dump(t, e)) {
		t.Error("failed replay changed the working catalog")
	}
}

func TestRebuildRejectsMissingOrChangedPack(t *testing.T) {
	for _, problem := range []string{"missing", "changed"} {
		t.Run(problem, func(t *testing.T) {
			dir := t.TempDir()
			e := openAt(t, dir)
			installed := legacyPack(t, e)
			before := dump(t, e)
			if before["card"] == "" {
				t.Fatal("demo pack has no cards")
			}
			switch problem {
			case "missing":
				if err := os.Rename(installed, installed+".away"); err != nil {
					t.Fatal(err)
				}
			case "changed":
				// A valid, empty batch under exactly the same manifest version.
				if err := os.WriteFile(filepath.Join(installed, "notes.jsonl"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.RebuildCatalog(); err == nil || !strings.Contains(err.Error(), "demo") {
				t.Errorf("expected rebuild error identifying the pack, got %v", err)
			}
			if after := dump(t, e); !maps.Equal(before, after) {
				t.Errorf("failed rebuild changed catalog or models: %d cards -> %d", strings.Count(before["card"], "\n"), strings.Count(after["card"], "\n"))
			}
		})
	}
}

func TestRebuildKeepsBatchSourceType(t *testing.T) {
	e := open(t)
	if _, err := e.ApplyBatch("script:helper", "script:helper", wordBatch()); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	var typ string
	if err := e.DB.QueryRow(`SELECT type FROM source WHERE id='script:helper'`).Scan(&typ); err != nil {
		t.Fatal(err)
	}
	if typ != "generator" {
		t.Errorf("rebuilt script source as %q, want generator", typ)
	}
}

func TestRebuildCatalogRollsBackOnModelFailure(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	answerRight(t, e, c)
	before := dump(t, e)
	// A catalog replay would remove the batch, but the model replay cannot
	// finish. Neither half of the rebuild should replace the working state.
	void := &ledger.Event{Actor: "me", Verb: ledger.Voided, RefID: onlyEvent(t, e, ledger.Proposed).ID}
	if err := ledger.Append(e.DB, void); err != nil {
		t.Fatal(err)
	}
	bad := &ledger.Event{Actor: "me", Verb: ledger.Answered, V: 2, CardID: c.View.CardID, Correct: ledger.Bool(true)}
	if err := ledger.Append(e.DB, bad); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err == nil {
		t.Fatal("rebuild accepted an incomplete assessment")
	}
	if !maps.Equal(before, dump(t, e)) {
		t.Error("model failure committed a partial rebuild")
	}
}
