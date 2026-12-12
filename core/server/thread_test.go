package server_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

func TestSelfReminder(t *testing.T) {
	e, ts := setup(t)
	_, tok, err := e.CreateToken("me", []string{"learn"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 3, 15, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return now }
	if _, err := e.SetConfigValue("me", "timezone", "UTC"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.QuickAdd("me", "qa", map[string]any{"question": "Two plus two?", "answer": "Four", "topic": "math"}); err != nil {
		t.Fatal(err)
	}
	start := func() *engine.Shown {
		s, err := e.StartSessionWith("me", engine.StartOptions{Topic: "me.math"})
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Advance("me", s.ID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := start()
	if c == nil {
		t.Fatal("missing card")
	}
	respond := func(c *engine.Shown, days string) int {
		code, _ := api(t, ts, "POST", "/api/v1/sessions/"+c.Session.ID+"/respond", tok, `{"attempt_id":"`+c.Session.AttemptID+`","self":4,"remind_days":`+days+`}`)
		return code
	}
	if _, page, _ := get(t, ts, "/play"); !strings.Contains(page, "remind_days") {
		t.Fatal("missing self-assessment control")
	}
	if respond(c, "-1") != 400 || respond(c, "3") != 200 {
		t.Fatal("reminder not accepted")
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(56 * time.Hour)
	if start() != nil {
		t.Fatal("returned before reminder")
	}
	now = now.Add(time.Hour)
	c = start()
	if c == nil || c.Pool != "reminder" {
		t.Fatalf("missing reminder: %+v", c)
	}
	if respond(c, "0") != 200 {
		t.Fatal("decline reminder")
	}
	if start() != nil {
		t.Fatal("immediate repeat")
	}
	sum, err := e.LearnerSummary()
	if err != nil || sum.AnsweredDay != 0 || sum.Limits.NewToday != 0 || sum.Limits.DueNow != 0 {
		t.Fatalf("self-assessment entered reviews: %+v %v", sum, err)
	}
}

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
