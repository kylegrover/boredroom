package engine

import "testing"

func TestDistinctFields(t *testing.T) {
	got := distinctFields("Spain", []FieldView{{Name: "Area", Value: "Western Europe"}, {Name: "Aside", Value: "Capital: Madrid."},
		{Name: "Aliases", Value: "Spain"}, {Name: "Area", Value: "Europe"}, {Name: "Capital", Value: "Madrid"}, {Name: "Capital", Value: "Madrid"}})
	if len(got) != 2 || got[0].Value != "Western Europe" || got[1].Value != "Madrid" {
		t.Fatal(got)
	}
}
