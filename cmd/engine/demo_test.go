package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDemoIsIsolated(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "not-an-instance")
	if err := run([]string{"demo", "--data", dest}); err == nil || !strings.Contains(err.Error(), "demo takes no arguments") {
		t.Fatalf("demo accepted flags or looked for a real instance: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
