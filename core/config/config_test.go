package config

import (
	"reflect"
	"testing"
)

func TestYAMLRoundTrip(t *testing.T) {
	in := []byte(`
session:
  size: 8
  target_success: [0.7, 0.9]
interests:
  geo.flags: 0.8
  lang.spanish: 0.3
timezone: Europe/Madrid
`)
	flat, err := ParseYAML(in)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"session.size":           8.0,
		"session.target_success": []any{0.7, 0.9},
		"interests":              map[string]any{"geo.flags": 0.8, "lang.spanish": 0.3},
		"timezone":               "Europe/Madrid",
	}
	if !reflect.DeepEqual(flat, want) {
		t.Fatalf("flat = %#v", flat)
	}
	out, err := ToYAML(flat, "header")
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseYAML(out)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, flat) {
		t.Fatalf("round trip changed values:\n%s", out)
	}
}

func TestValidate(t *testing.T) {
	for _, c := range []struct {
		key string
		v   any
		ok  bool
	}{
		{"session.size", 5.0, true},
		{"session.size", "five", false},
		{"session.size", -1.0, false},
		{"timezone", "Mars/Olympus", false},
		{"interests", map[string]any{"geo": 1.5}, false},
		{"nonsense.key", 1.0, false},
		{"x.plugin.anything", "ok", true},
	} {
		if err := Validate(c.key, c.v); (err == nil) != c.ok {
			t.Errorf("Validate(%s, %v) = %v, want ok=%v", c.key, c.v, err, c.ok)
		}
	}
}

func TestDiffReplace(t *testing.T) {
	cur := map[string]any{"session.size": 8.0, "timezone": "UTC"}
	cs, err := Diff(cur, map[string]any{"session.size": 9.0}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].Key != "session.size" || cs[1].Key != "timezone" || cs[1].New != nil {
		t.Fatalf("changes = %+v", cs)
	}
}
