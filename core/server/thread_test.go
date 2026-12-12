package server_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/ledger"
)

func TestOneQuestion(t *testing.T) {
	e, ts := setup(t)
	_, tok, err := e.CreateToken("me", []string{"learn"})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	code, q := api(t, ts, "GET", "/api/v1/thread", tok, "")
	if code != 200 || q["prompt"] == nil {
		t.Fatalf("missing question: %d %v", code, q)
	}
	key := q["offer"].(string)
	_, home, _ := get(t, ts, "/")
	if !strings.Contains(home, key) || strings.Contains(home, "runaway greenhouse") || strings.Contains(home, "A day on Venus") {
		t.Fatal("home preview incorrect")
	}
	if id, _ := ledger.LastID(e.DB); id != before {
		t.Fatal("preview wrote events")
	}
	form := url.Values{"offer": {key}, "answer": {"Venus"}}
	res := post(t, ts, "/thread", form)
	path := res.Header.Get("Location")
	if res.StatusCode != 303 || !strings.HasPrefix(path, "/thread/") {
		t.Fatal(res.StatusCode, path)
	}
	if res := post(t, ts, "/thread", form); res.StatusCode != 409 {
		t.Fatal("duplicate", res.StatusCode)
	}
	_, body, _ := get(t, ts, path)
	if !strings.Contains(body, "runaway greenhouse") || strings.Contains(body, "243 Earth days") {
		t.Fatal("wrong feedback", body)
	}
	if code, o := api(t, ts, "POST", "/api/v1"+path, tok, `{"action":"save"}`); code != 200 || o["state"] != "saved" {
		t.Fatal(code, o)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	_, saved, _ := get(t, ts, "/saved")
	if !strings.Contains(saved, path) {
		t.Fatal("missing saved detour")
	}
	if res := post(t, ts, path, url.Values{"action": {"read"}}); res.StatusCode != 303 {
		t.Fatal(res.StatusCode)
	}
	_, body, _ = get(t, ts, path)
	if !strings.Contains(body, "243 Earth days") {
		t.Fatal("missing reading")
	}
	if code, o := api(t, ts, "POST", "/api/v1"+path, tok, `{"action":"finish"}`); code != 200 || o["state"] != "finished" {
		t.Fatal(code, o)
	}
	if res := post(t, ts, path, url.Values{"action": {"finish"}}); res.StatusCode != 409 {
		t.Fatal("duplicate completion", res.StatusCode)
	}
	summary, err := e.LearnerSummary()
	if err != nil || summary.AnsweredDay != 1 || summary.CorrectDay != 1 || summary.Limits.NewToday != 1 {
		t.Fatal(summary, err)
	}
}
