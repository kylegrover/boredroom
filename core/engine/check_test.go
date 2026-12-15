package engine_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
)

func copyDemo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(demoPack)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func rules(r *engine.CheckReport) []string {
	var out []string
	for _, f := range r.Findings {
		out = append(out, f.Severity+" "+f.Rule)
	}
	return out
}

func TestCheckPackDemoIsClean(t *testing.T) {
	r, err := engine.CheckPack(demoPack, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Cards == 0 || len(r.Findings) != 0 {
		t.Fatalf("demo pack: %d cards, findings %v", r.Cards, r.Findings)
	}
}

// The checker runs cards through real grading: a numeric card whose answer
// isn't a number can never be answered right, an empty cloze gap has no
// answer, and a prompt that spells out its answer is flagged.
func TestCheckPackFindsBrokenCards(t *testing.T) {
	dir := t.TempDir()
	writePackFile(t, dir, "manifest.yaml", "id: broken\nversion: 0.1.0\n")
	if err := os.Mkdir(filepath.Join(dir, "kinds"), 0o750); err != nil {
		t.Fatal(err)
	}
	writePackFile(t, dir, "kinds/q.yaml", `id: broken/q
version: 1
fields:
  key: {type: string, key: true}
  q: {type: text, primary: true}
  a: {type: text}
  s: {type: text}
templates:
  num:
    exercise: typed
    grading: numeric
    prompt: "{{q}}"
    answer: "{{a}}"
    requires: [a]
    concepts: ["broken.q"]
  gap:
    exercise: cloze
    text: "{{s}}"
    requires: [s]
    concepts: ["broken.q"]
`)
	writePackFile(t, dir, "notes.jsonl", `{"kind":"broken/q","fields":{"key":"one","q":"How many?","a":"about twelve"}}
{"kind":"broken/q","fields":{"key":"two","q":"Which planet is Mars?","a":"4"}}
{"kind":"broken/q","fields":{"key":"three","q":"x","s":"No gap here."}}
`)
	r, err := engine.CheckPack(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	got := rules(r)
	for _, want := range []string{"error rejects-own-answer", "error no-answer"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	if r.Errors() == 0 {
		t.Fatal("no errors counted")
	}
}

// Checking against the previous folder reports what the update retires.
func TestCheckPackAgainstPrevious(t *testing.T) {
	dir := copyDemo(t)
	writePackFile(t, dir, "notes.jsonl", `{"kind":"demo/shape","fields":{"key":"circle","name":"Circle","picture":"assets/circle.svg"}}`+"\n")
	r, err := engine.CheckPack(dir, demoPack)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rules(r), "warning retires-notes") || r.Stats.Retired == 0 {
		t.Fatalf("retirement not reported: %v %+v", rules(r), r.Stats)
	}
}

// The diff is about card IDs, since history attaches to them: a card whose
// answer changed under the same ID is reported with before and after.
func TestDiffPacks(t *testing.T) {
	dir := copyDemo(t)
	b, err := os.ReadFile(filepath.Join(dir, "notes.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var kept []byte
	for line := range bytes.Lines(b) {
		switch {
		case bytes.Contains(line, []byte(`"key":"circle"`)):
			continue // retired
		case bytes.Contains(line, []byte(`"key":"mars"`)):
			line = bytes.Replace(line, []byte(`"name":"Mars"`), []byte(`"name":"Mars (the red planet)"`), 1)
		}
		kept = append(kept, line...)
	}
	kept = append(kept, `{"kind":"demo/shape","fields":{"key":"oval","name":"Oval","picture":"assets/circle.svg"}}`+"\n"...)
	writePackFile(t, dir, "notes.jsonl", string(kept))
	d, err := engine.DiffPacks(demoPack, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(d.Added, "demo:oval#name-it") || !slices.Contains(d.Retired, "demo:circle#name-it") {
		t.Fatalf("added %v retired %v", d.Added, d.Retired)
	}
	var mars bool
	for _, c := range d.Changed {
		if strings.HasPrefix(c.Card, "demo:mars#") {
			mars = true
		}
	}
	if !mars || d.Unchanged == 0 {
		t.Fatalf("changed %+v unchanged %d", d.Changed, d.Unchanged)
	}
	same, err := engine.DiffPacks(demoPack, demoPack)
	if err != nil || len(same.Added)+len(same.Retired)+len(same.Changed) != 0 {
		t.Fatalf("identical folders differ: %+v %v", same, err)
	}
}
