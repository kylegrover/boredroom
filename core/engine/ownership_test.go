package engine_test

import (
	"maps"
	"testing"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/ledger"
)

func TestSourceOwnership(t *testing.T) {
	e := open(t)
	b := wordBatch()
	b.Concepts = []catalog.Concept{{ID: "demo.colors", Title: "Colors"}, {ID: "demo.sky", Title: "Sky"}}
	edge := catalog.Edge{Src: "demo.colors", Dst: "demo.sky", Type: "related", Weight: 1}
	b.Edges = []catalog.Edge{edge}
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	// Shared kinds and concept references are fine; same local key, different source.
	other := catalog.NoteBatch{Notes: wordBatch().Notes}
	if _, err := e.ApplyBatch("script:other", "script:other", other); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Cat.Note(e.DB, "other:one"); err != nil {
		t.Fatal(err)
	}
	// Even a source with the same short prefix cannot take an existing ID.
	if _, err := e.ApplyBatch("script:helper", "script:helper", other); err == nil {
		t.Fatal("note source compared only by prefix")
	}
	edge.Weight = 9
	foreign := wordBatch().Notes[0]
	foreign.ID = "helper:one"
	foreign.Fields["word"] = "changed"
	for name, bad := range map[string]catalog.NoteBatch{
		"note":    {Notes: []catalog.NoteIn{foreign}},
		"retire":  {Retire: []string{"helper:one"}},
		"concept": {Concepts: []catalog.Concept{{ID: "demo.colors", Title: "Changed"}}},
		"edge":    {Edges: []catalog.Edge{edge}},
	} {
		t.Run(name, func(t *testing.T) {
			before := dump(t, e)
			last, _ := ledger.LastID(e.DB)
			bad.Concepts = append([]catalog.Concept{{ID: "new.topic"}}, bad.Concepts...)
			if _, err := e.ApplyBatch("me", "script:other", bad); err == nil {
				t.Fatal("foreign edit accepted")
			}
			if got, _ := ledger.LastID(e.DB); got != last || !maps.Equal(before, dump(t, e)) {
				t.Fatal("partial batch committed")
			}
		})
	}
	before := dump(t, e)
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, dump(t, e)) {
		t.Fatal("ownership drift on replay")
	}
}
