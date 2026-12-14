package server_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/ledger"
)

func TestIntake(t *testing.T) {
	e, ts := setup(t)
	const path = "/intake/demo"
	const form = `{"id":"demo","subject":"Sample","sections":[{"title":"First","questions":[{"id":"mode","prompt":"Which?","choices":["One","Two"],"multiple":true},{"id":"note","prompt":"Why?"}]},{"title":"Second","questions":[{"id":"confidence","prompt":"How sure?","choices":["Quite","Unsure"]}]}]}`
	if code, _, _ := get(t, ts, path); code != 404 {
		t.Fatal(code)
	}
	if err := e.InstallIntake([]byte(form)); err != nil {
		t.Fatal(err)
	}
	if err := e.InstallIntake([]byte(form)); err == nil {
		t.Fatal("overwrote existing questionnaire")
	}
	before, _ := ledger.LastID(e.DB)
	if _, page, _ := get(t, ts, "/intake"); !strings.Contains(page, path) {
		t.Fatal("missing intake")
	}
	check := func(want string) string {
		t.Helper()
		code, page, _ := get(t, ts, path)
		if code != 200 || !strings.Contains(page, want) {
			t.Fatalf("expected %q: %d %.300s", want, code, page)
		}
		_, rest, _ := strings.Cut(page, `name="revision" value="`)
		rev, _, _ := strings.Cut(rest, `"`)
		if rev == "" {
			t.Fatal("missing revision")
		}
		return rev
	}
	rev := check(`type="checkbox"`)
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("GET wrote history")
	}
	submit := func(action string, values url.Values, status int) {
		t.Helper()
		values.Set("revision", rev)
		values.Set("action", action)
		if got := post(t, ts, path, values).StatusCode; got != status {
			t.Fatalf("%s: got %d want %d", action, got, status)
		}
	}
	submit("next", url.Values{"q.mode": {"bad"}}, 400)
	a := url.Values{"q.mode": {"One", "Two"}, "q.note": {"<b>private</b>"}}
	submit("save", a, 303)
	submit("save", a, 409)
	rev = check("&lt;b&gt;private&lt;/b&gt;")
	check(`value="Two" checked`)
	submit("next", a, 303)
	rev = check("Second")
	submit("next", url.Values{}, 303)
	rev = check("Skipped")
	check("One · Two")
	submit("finish", url.Values{}, 303)
	rev = check("Your starting point")
	all, err := e.Intakes()
	if err != nil || !all["demo"].Finished || len(all["demo"].Answers) != 2 {
		t.Fatal("wrong completed intake", err)
	}
	submit("edit", url.Values{}, 303)
	check("First")
	events, err := ledger.List(e.DB, ledger.Filter{After: before})
	if err != nil || len(events) != 5 {
		t.Fatalf("history %d: %v", len(events), err)
	}
	for _, ev := range events {
		if ev.Verb != "intake.saved" {
			t.Fatal(ev.Verb)
		}
	}
}
