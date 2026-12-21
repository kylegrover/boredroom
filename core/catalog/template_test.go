package catalog

import "testing"

// Feedback is prose, so it shows one form of a value that accepts several.
func TestExpandText(t *testing.T) {
	fields := map[string]any{"name": "Arland", "capital": "Port One | Port Two", "note": "Either | or"}
	for tmpl, want := range map[string]string{
		"{{name}}. Capital: {{capital}}.": "Arland. Capital: Port One.",
		"{{note}}":                        "Either | or", // a whole field is the author's own text
		"{{missing}}":                     "",
	} {
		if got := ExpandText(tmpl, fields); got != want {
			t.Errorf("%s: got %q, want %q", tmpl, got, want)
		}
	}
}
