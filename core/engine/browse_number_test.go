package engine

import "testing"

func TestGroupDigits(t *testing.T) {
	for in, want := range map[string]string{"43844111": "43,844,111", "100000": "100,000", "12345": "12,345", "2363325": "2,363,325", "-2363325": "-2,363,325", "1463865525": "1,463,865,525", "1234567890123": "1,234,567,890,123", "-12345": "-12,345", "-100000": "-100,000",
		"1889": "1889", "12345.5": "12345.5", "": "", "about 50000": "about 50000"} {
		if got := groupDigits(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
