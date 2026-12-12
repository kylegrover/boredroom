package engine_test

import (
	"errors"
	"maps"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

func draftNotes(keys ...string) engine.Draft {
	var d engine.Draft
	d.Provenance.Reference = "example:revision-1"
	d.Provenance.Method = "manual"
	d.Provenance.Reason = "Review colors"
	for _, key := range keys {
		d.Notes = append(d.Notes, catalog.NoteIn{Key: key, Kind: "me/term", Fields: map[string]any{"topic": "words.colors", "prompt": "Color of grass", "answer": "green"}})
	}
	return d
}

func TestProposalLifecycle(t *testing.T) {
	dir := t.TempDir()
	e := openAt(t, dir)
	const src = "agent:helper"
	submit := func(d engine.Draft) string {
		t.Helper()
		p, err := e.SubmitDraft(src, d)
		if err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	first := submit(draftNotes("one", "two"))
	second := submit(draftNotes("three", "two"))
	if err := e.RebuildCatalog(); err != nil || e.HasContent() {
		t.Fatalf("draft published by replay: %v", err)
	}
	if _, err := e.ReviewDraft("me", first, "accept"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first, onlyEvent(t, e, ledger.Proposed).ID} {
		if err := e.Void("me", id, "test"); err == nil {
			t.Fatal("void bypassed review")
		}
	}
	if _, err := e.ReviewDraft("me", second, "accept"); !errors.Is(err, engine.ErrProposalConflict) {
		t.Fatalf("overlap: %v", err)
	}
	if _, err := e.Cat.Note(e.DB, "helper:three"); err == nil {
		t.Fatal("partial acceptance")
	}
	if _, err := e.ReviewDraft("me", second, "reject"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReviewDraft("me", second, "accept"); !errors.Is(err, engine.ErrProposalConflict) {
		t.Fatalf("rejected proposal accepted: %v", err)
	}
	c := termRound(t, e)
	answerRight(t, e, c)
	before := dump(t, e)
	if _, err := e.ReviewDraft("me", first, "withdraw"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SubmitDraft(src, draftNotes("one")); !errors.Is(err, engine.ErrProposalConflict) {
		t.Fatalf("retired ID reused: %v", err)
	}
	if e.HasContent() {
		t.Fatal("withdrawn notes still active")
	}
	after := dump(t, e)
	if before["d_card_memory"] == "" || before["d_card_memory"] != after["d_card_memory"] || before["d_concept"] != after["d_concept"] {
		t.Fatal("lost learning history")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e = openAt(t, dir)
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(after, dump(t, e)) {
		t.Fatal("replay changed state")
	}
	for id, want := range map[string]string{first: "withdrawn", second: "rejected"} {
		p, err := e.Proposal(id)
		if err != nil || p.Status != want || p.Provenance.Method != "manual" {
			t.Fatalf("proposal: %+v %v", p, err)
		}
	}
}

func TestDraftIdentity(t *testing.T) {
	e := open(t)
	const src = "agent:helper"
	d := draftNotes("one")
	p, err := e.SubmitDraft(src, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReviewDraft("me", p.ID, "accept"); err != nil {
		t.Fatal(err)
	}
	d.Notes[0].Fields["answer"] = "edited"
	if _, err := e.ApplyBatch("me", src, catalog.NoteBatch{Notes: d.Notes}); err == nil {
		t.Fatal("an unrelated batch took over a withdrawable ID")
	}
}

func TestDraftKindChange(t *testing.T) {
	e := open(t)
	const src = "agent:helper"
	b := wordBatch()
	notes := b.Notes
	b.Notes = nil
	if _, err := e.ApplyBatch("me", src, b); err != nil {
		t.Fatal(err)
	}
	d := draftNotes()
	d.Notes = notes
	p, err := e.SubmitDraft(src, d)
	if err != nil {
		t.Fatal(err)
	}
	b.Kinds[0].Version++
	if _, err := e.ApplyBatch("me", src, b); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReviewDraft("me", p.ID, "accept"); !errors.Is(err, engine.ErrProposalConflict) {
		t.Fatalf("stale draft: %v", err)
	}
}
