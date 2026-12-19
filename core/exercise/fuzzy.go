package exercise

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Match is how close a typed answer was.
type Match int

const (
	NoMatch     Match = iota
	Exact             // same after case, spacing and punctuation
	AccentsOnly       // differs only in accents (Bogota vs Bogotá)
	Typo              // within a small edit distance
)

func normSpace(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// normalize lowercases, drops punctuation and collapses spaces. Periods and
// apostrophes vanish without leaving a space.
func normalize(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r):
			b.WriteRune(r)
			space = false
		case r == '.' || r == '\'' || r == '’':
			// "D.C." and "it's" read the same without the marks.
		case !space && b.Len() > 0:
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// fold removes accents: "Bogotá" -> "bogota". Hangul and other scripts that
// decompose under NFD are recomposed, so only combining marks go.
func fold(s string) string {
	return norm.NFC.String(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s)))
}

// AnswerKey indexes exact or accent-only matches without accepting typos.
func AnswerKey(s string) string { return fold(normalize(norm.NFC.String(s))) }

// FuzzyMatch compares a typed answer with the accepted alternatives.
func FuzzyMatch(given string, accepted []string) Match {
	g := normalize(norm.NFC.String(given))
	if g == "" {
		return NoMatch
	}
	best := NoMatch
	for _, a := range accepted {
		e := normalize(norm.NFC.String(a))
		switch {
		case g == e:
			return Exact
		case fold(g) == fold(e):
			best = AccentsOnly
		case best == NoMatch && levenshtein([]rune(fold(g)), []rune(fold(e))) <= allowed(len([]rune(e))):
			best = Typo
		}
	}
	return best
}

func allowed(n int) int {
	switch {
	case n <= 4:
		return 0
	case n <= 8:
		return 1
	default:
		return 2
	}
}

func levenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// Fold removes accents for sorting and searching: "Bogotá" -> "Bogota".
func Fold(s string) string { return fold(s) }
