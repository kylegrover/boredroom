package server_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

// What the page hands over is enough to start again somewhere else.
func TestDownloadedCopyRestores(t *testing.T) {
	e, ts := setup(t)
	if err := e.Steer("me", "demo.planets", "more"); err != nil {
		t.Fatal(err)
	}
	last, _ := ledger.LastID(e.DB)
	res, err := ts.Client().Get(ts.URL + "/data/copy.db")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") {
		t.Fatal(res.StatusCode, err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "copy.db"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := engine.Restore(filepath.Join(dir, "copy.db"), filepath.Join(dir, "new")); err != nil {
		t.Fatal(err)
	}
	got, err := engine.Open(filepath.Join(dir, "new"))
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	if id, _ := ledger.LastID(got.DB); id != last || !got.HasContent() {
		t.Fatal("incomplete copy", id, last)
	}
	code, text, _ := get(t, ts, "/data/history.jsonl")
	if n := strings.Count(text, "\n"); code != 200 || n < 2 || !strings.Contains(text, `"steered"`) {
		t.Fatal(code, n)
	}
	if after, _ := ledger.LastID(e.DB); after != last {
		t.Fatal("downloading wrote history")
	}
}
