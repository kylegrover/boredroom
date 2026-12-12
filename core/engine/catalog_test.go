package engine_test

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/ledger"
)

func TestRebuildRejectsMissingOrChangedPack(t *testing.T) {
	for _, problem := range []string{"missing", "changed"} {
		t.Run(problem, func(t *testing.T) {
			dir := t.TempDir()
			e := openAt(t, dir)
			installAll(t, e)
			before := dump(t, e)
			if before["card"] == "" {
				t.Fatal("demo pack has no cards")
			}
			installed := filepath.Join(dir, "packs", "demo")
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
