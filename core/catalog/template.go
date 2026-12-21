package catalog

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var placeholderRE = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_]+)\s*\}\}`)

// Placeholders lists the field names a template string refers to.
func Placeholders(s string) []string {
	var out []string
	for _, m := range placeholderRE.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

// FieldString renders one field value as text. Lists join with " | ", the
// separator answers use for accepted alternatives.
func FieldString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			if s := FieldString(e); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " | ")
	case []string:
		return strings.Join(x, " | ")
	default:
		return fmt.Sprint(x)
	}
}

// Expand fills {{field}} placeholders from fields.
func Expand(tmpl string, fields map[string]any) string {
	return placeholderRE.ReplaceAllStringFunc(tmpl, func(m string) string {
		name := placeholderRE.FindStringSubmatch(m)[1]
		return FieldString(fields[name])
	})
}

// ExpandText fills placeholders for reading rather than matching: inside a
// sentence, a field listing alternatives ("A | B") shows only the first. A
// template that is just one field is the author's own text and stays whole.
func ExpandText(tmpl string, fields map[string]any) string {
	if _, ok := SoleField(tmpl); ok {
		return Expand(tmpl, fields)
	}
	return placeholderRE.ReplaceAllStringFunc(tmpl, func(m string) string {
		v := FieldString(fields[placeholderRE.FindStringSubmatch(m)[1]])
		if strings.Contains(v, "|") {
			return First(v)
		}
		return v
	})
}

// SoleField returns the field name when tmpl is exactly one placeholder.
func SoleField(tmpl string) (string, bool) {
	m := placeholderRE.FindStringSubmatch(strings.TrimSpace(tmpl))
	if m == nil || m[0] != strings.TrimSpace(tmpl) {
		return "", false
	}
	return m[1], true
}

// Alternatives splits an answer on "|" into trimmed, non-empty alternatives.
func Alternatives(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "|") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// First returns the first alternative of an answer, for display.
func First(s string) string {
	if a := Alternatives(s); len(a) > 0 {
		return a[0]
	}
	return ""
}

// Slug turns a value into a concept id segment: lowercase letters, digits
// and hyphens.
func Slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// ExpandConcept fills a concept pattern, slugging each value so the result
// is a valid dotted id. It also returns a title for the last segment when
// that segment was a single placeholder.
func ExpandConcept(pattern string, fields map[string]any) (id, lastValue string) {
	segs := strings.Split(pattern, ".")
	for i, seg := range segs {
		raw := ""
		segs[i] = placeholderRE.ReplaceAllStringFunc(seg, func(m string) string {
			name := placeholderRE.FindStringSubmatch(m)[1]
			raw = First(FieldString(fields[name]))
			if strings.Contains(raw, ".") && ValidConceptID(raw) {
				return raw // a concept-valued field, used as is
			}
			return Slug(raw)
		})
		if i == len(segs)-1 {
			if f, ok := SoleField(seg); ok {
				lastValue = First(FieldString(fields[f]))
			}
		}
	}
	return strings.Join(segs, "."), lastValue
}

// ValidConceptID reports whether id is a dotted id of non-empty segments.
func ValidConceptID(id string) bool {
	if id == "" {
		return false
	}
	for _, seg := range strings.Split(id, ".") {
		if seg == "" {
			return false
		}
		for _, r := range seg {
			if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_') {
				return false
			}
		}
	}
	return true
}

// ParentID returns the dotted parent of a concept id, or "".
func ParentID(id string) string {
	if i := strings.LastIndexByte(id, '.'); i > 0 {
		return id[:i]
	}
	return ""
}

// Humanize turns a concept segment into a readable title.
func Humanize(seg string) string {
	seg = strings.ReplaceAll(strings.ReplaceAll(seg, "-", " "), "_", " ")
	if seg == "" {
		return seg
	}
	r := []rune(seg)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// Subject names the area a concept belongs to, for interleaving, steering
// and the summary: the first two segments (music.chords.minor is
// music.chords), or three when the id is deeper (cooking.knife.cuts.julienne
// is cooking.knife.cuts), so the parts of a deep topic stay separate.
func Subject(id string) string {
	segs := strings.Split(id, ".")
	switch {
	case len(segs) >= 4:
		return strings.Join(segs[:3], ".")
	case len(segs) >= 2:
		return strings.Join(segs[:2], ".")
	}
	return id
}
