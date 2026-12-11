package ledger_test

import (
	"testing"

	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/store"
)

func TestLedgerIsAppendOnly(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ms, _ := store.CoreMigrations()
	if _, err := store.Migrate(db, ms, ""); err != nil {
		t.Fatal(err)
	}
	ev := &ledger.Event{Actor: "me", Verb: ledger.Steered, ConceptID: "demo.planets"}
	ev.SetData(map[string]string{"direction": "more"})
	if err := ledger.Append(db, ev); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE event SET actor='someone' WHERE id=?`, ev.ID); err == nil {
		t.Error("UPDATE on the ledger succeeded; it must be rejected")
	}
	if _, err := db.Exec(`DELETE FROM event WHERE id=?`, ev.ID); err == nil {
		t.Error("DELETE on the ledger succeeded; it must be rejected")
	}
	got, err := ledger.Get(db, ev.ID)
	if err != nil || got.Actor != "me" {
		t.Fatalf("event changed or missing: %+v %v", got, err)
	}
}

func TestAppendValidates(t *testing.T) {
	db, _ := store.Open(":memory:")
	defer db.Close()
	ms, _ := store.CoreMigrations()
	store.Migrate(db, ms, "")
	bad := []*ledger.Event{
		{Actor: "", Verb: ledger.Steered},
		{Actor: "me", Verb: "made_up"},
		{Actor: "me", Verb: ledger.Voided},
		{Actor: "me", Verb: ledger.Steered, Data: []byte("{not json")},
	}
	for _, e := range bad {
		if err := ledger.Append(db, e); err == nil {
			t.Errorf("Append(%+v) succeeded, want an error", e)
		}
	}
	ok := &ledger.Event{Actor: "agent:tutor", Verb: "x.tutor.noted"}
	if err := ledger.Append(db, ok); err != nil {
		t.Errorf("plugin verb rejected: %v", err)
	}
}

func TestIDsAreOrdered(t *testing.T) {
	prev := ""
	for i := 0; i < 1000; i++ {
		id := ledger.NewID()
		if id <= prev {
			t.Fatalf("id %s not after %s", id, prev)
		}
		prev = id
	}
}
