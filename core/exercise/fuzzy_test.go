package exercise

import "testing"

func TestFuzzyMatch(t *testing.T) {
	cases := []struct {
		given  string
		accept []string
		want   Match
	}{
		{"Paris", []string{"Paris"}, Exact},
		{"  paris ", []string{"Paris"}, Exact},
		{"bogota", []string{"Bogotá"}, AccentsOnly},
		{"Bogotá", []string{"Bogotá"}, Exact},
		{"Washington", []string{"Washington, D.C.", "Washington"}, Exact},
		{"washington dc", []string{"Washington, D.C."}, Exact},
		{"Canbera", []string{"Canberra"}, Typo},
		{"Ottowa", []string{"Ottawa"}, Typo},
		{"Lima", []string{"Rome"}, NoMatch},
		{"fue", []string{"fui"}, NoMatch}, // short words get no typo allowance
		{"", []string{"x"}, NoMatch},
		{"el perro", []string{"el perro", "perro"}, Exact},
		{"perro", []string{"el perro", "perro"}, Exact},
	}
	for _, c := range cases {
		if got := FuzzyMatch(c.given, c.accept); got != c.want {
			t.Errorf("FuzzyMatch(%q, %q) = %v, want %v", c.given, c.accept, got, c.want)
		}
	}
}

func TestSplitCloze(t *testing.T) {
	b, gap, hint, a := splitCloze("Ayer [[fui::ir]] al cine.")
	if b != "Ayer " || gap != "fui" || hint != "ir" || a != " al cine." {
		t.Fatalf("got %q %q %q %q", b, gap, hint, a)
	}
	_, gap, hint, _ = splitCloze("Yo [[soy]] de aquí")
	if gap != "soy" || hint != "" {
		t.Fatalf("got %q %q", gap, hint)
	}
}
