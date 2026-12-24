package server_test

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/server"
	"github.com/kylegrover/boredroom/core/session"
)

func setup(t *testing.T) (*engine.Engine, *httptest.Server) {
	t.Helper()
	e, err := engine.Open("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	if _, _, err := e.InstallPack("../../examples/packs/demo", "me"); err != nil {
		t.Fatalf("install demo: %v", err)
	}
	s, err := server.New(e, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	return e, ts
}

func get(t *testing.T, ts *httptest.Server, path string) (int, string, http.Header) {
	t.Helper()
	res, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func TestPackImagesSurviveReimport(t *testing.T) {
	e, ts := setup(t)
	image := func() string {
		t.Helper()
		n, err := e.Cat.Note(e.DB, "demo:circle")
		if err != nil {
			t.Fatal(err)
		}
		return exercise.AssetURL(n, n.Fields["picture"].(string))
	}
	first := image()
	code, old, _ := get(t, ts, first)
	if code != 200 || old == "" {
		t.Fatalf("original image %s: %d", first, code)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../examples/packs/demo")); err != nil {
		t.Fatal(err)
	}
	const changed = "<svg><!-- updated --></svg>"
	if err := os.WriteFile(filepath.Join(dir, "assets", "circle.svg"), []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	// Force a failure at ledger append, after the catalog write.
	if _, _, err := e.InstallPack(dir, ""); err == nil {
		t.Fatal("accepted missing actor")
	}
	if _, body, _ := get(t, ts, first); body != old {
		t.Error("failed import changed the published image")
	}
	if _, _, err := e.InstallPack(dir, "me"); err != nil {
		t.Fatal(err)
	}
	second := image()
	if second == first {
		t.Error("image-only edit reused the old URL")
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RemovePack("demo", "me"); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{first: old, second: changed} {
		code, body, h := get(t, ts, path)
		if code != 200 || body != want || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("%s: got %d or incorrect image/headers", path, code)
		}
	}
	for _, suffix := range []string{"", "?rev=missing"} {
		if code, _, _ := get(t, ts, "/packs/demo/assets/circle.svg"+suffix); code != 404 {
			t.Errorf("missing or unknown revision %q got %d", suffix, code)
		}
	}
}

func TestPages(t *testing.T) {
	_, ts := setup(t)
	for _, p := range []string{"/", "/play", "/browse", "/browse/demo", "/browse/demo.planets", "/me", "/saved", "/settings", "/healthz", "/manifest.webmanifest", "/sw.js", "/static/app.css", "/static/print.css", "/static/app.js", "/static/outfit.ttf", "/static/grain.png", "/static/rocket.svg", "/static/orbit.svg", "/static/globe.svg", "/static/burst.svg", "/static/island.svg", "/static/shapes.svg", "/icon-192.png"} {
		code, body, h := get(t, ts, p)
		if code != 200 {
			t.Errorf("GET %s = %d: %.200s", p, code, body)
		}
		if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
			t.Errorf("GET %s: CSP missing or loose: %q", p, csp)
		}
		if strings.HasSuffix(p, "/") || !strings.Contains(p, ".") {
			if strings.Contains(body, "style=\"") || strings.Contains(body, "<script>") {
				t.Errorf("GET %s has inline style or script, which the CSP blocks", p)
			}
		}
	}
	_, body, _ := get(t, ts, "/")
	for _, want := range []string{`class="hub"`, "A round of everything", "Just one topic", "Look around"} {
		if !strings.Contains(body, want) {
			t.Errorf("home page lacks %q", want)
		}
	}
	// Static URLs carry a hash of the files, not the app version, so a
	// redeploy with changed CSS or JS is never served from a stale cache.
	if m := regexp.MustCompile(`/static/print\.css\?v=([0-9a-f]+)"`).FindStringSubmatch(body); m == nil || len(m[1]) != 10 {
		t.Errorf("home page static links lack a 10-char asset hash: %v", m)
	}
	_, body, _ = get(t, ts, "/play")
	if !strings.Contains(body, `id="stage"`) {
		t.Errorf("play page has no stage")
	}
	// With no round open, Play is a launcher with real choices, not one button.
	for _, want := range []string{"What do you feel like?", "A round of everything", `href="/maps"`, `href="/games"`} {
		if !strings.Contains(body, want) {
			t.Errorf("play launcher lacks %q", want)
		}
	}
	_, body, _ = get(t, ts, "/browse/demo.planets")
	if !strings.Contains(body, "Jupiter") || !strings.Contains(body, "Practice this topic") {
		t.Errorf("browse page lacks its notes: %.400s", body)
	}
	if code, _, _ := get(t, ts, "/browse/..bad"); code != 400 {
		t.Errorf("bad topic accepted: %d", code)
	}
	if code, _, _ := get(t, ts, "/packs/demo/../../go.mod"); code == 200 {
		t.Errorf("pack asset path escaped its folder")
	}
}

func TestCrossSitePostRefused(t *testing.T) {
	_, ts := setup(t)
	form := url.Values{"direction": {"more"}, "concept": {"demo.planets"}}
	for _, c := range []struct {
		name string
		hdr  map[string]string
		want int
	}{
		{"cross-site fetch", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"foreign origin", map[string]string{"Origin": "https://evil.example"}, 403},
		{"null origin", map[string]string{"Origin": "null"}, 403},
		{"same origin", map[string]string{"Sec-Fetch-Site": "same-origin"}, 303},
	} {
		req, _ := http.NewRequest("POST", ts.URL+"/steer", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range c.hdr {
			req.Header.Set(k, v)
		}
		cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if p := res.Header.Get("Referrer-Policy"); p != "same-origin" {
			t.Errorf("Referrer-Policy %q: browsers on plain HTTP would send Origin: null on our own forms", p)
		}
		if res.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", c.name, res.StatusCode, c.want)
		}
	}
}

func api(t *testing.T, ts *httptest.Server, method, path, token, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func TestInspection(t *testing.T) {
	for _, state := range []string{"idle", "new", "presented", "ended", "empty", "stale", "exhausted"} {
		t.Run(state, func(t *testing.T) {
			e, ts := setup(t)
			_, tok, err := e.CreateToken("script:test", []string{"learn"})
			if err != nil {
				t.Fatal(err)
			}
			paths := []string{"/play"}
			if state != "idle" {
				topic := ""
				if state == "empty" {
					topic = "missing"
				}
				st, err := e.StartSessionWith("me", engine.StartOptions{Topic: topic})
				if err != nil {
					t.Fatal(err)
				}
				paths = append(paths, "/api/v1/sessions/"+st.ID+"/current")
				switch state {
				case "ended":
					if err := e.EndSession("me", st.ID, "ended"); err != nil {
						t.Fatal(err)
					}
				case "presented", "stale", "exhausted":
					for i := 0; i < st.Size; i++ {
						c, err := e.Advance("me", st.ID)
						if err != nil || c == nil {
							t.Fatalf("present: %v", err)
						}
						if state != "exhausted" {
							break
						}
						if _, err := e.Respond("me", st.ID, c.Session.AttemptID, engine.Action{Kind: "skip"}); err != nil {
							t.Fatal(err)
						}
					}
					if state == "stale" {
						if _, err := e.RemovePack("demo", "me"); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			snapshot := func() []any {
				var n int
				var last string
				if err := e.DB.QueryRow("SELECT count(*),coalesce(max(id),'') FROM event").Scan(&n, &last); err != nil {
					t.Fatal(err)
				}
				st, err := session.Latest(e.DB)
				if err != nil {
					t.Fatal(err)
				}
				limits, err := session.ComputeLimits(e.DB, e.Now())
				if err != nil {
					t.Fatal(err)
				}
				return []any{n, last, st, limits}
			}
			for _, path := range paths {
				before := snapshot()
				for _, method := range []string{"GET", "HEAD", "GET"} {
					code, out := api(t, ts, method, path, tok, "")
					if code != 200 {
						t.Fatalf("%s %s: %d %v", method, path, code, out)
					}
					if after := snapshot(); !reflect.DeepEqual(before, after) {
						t.Fatalf("%s %s mutated state: %v -> %v", method, path, before, after)
					}
					if method == "GET" && path != "/play" && (out["done"] != (state == "ended") || (out["card"] != nil) != (state == "presented")) {
						t.Fatalf("unexpected current: %v", out)
					}
				}
			}
		})
	}
}

func TestAPIOnly(t *testing.T) {
	e, err := engine.Open("")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ts := httptest.NewServer(server.NewAPIOnly(e, nil))
	defer ts.Close()
	_, tok, err := e.CreateToken("agent:helper", []string{"propose"})
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := api(t, ts, "GET", "/api/v1/summary", tok, ""); code != 403 {
		t.Fatalf("wrong scope: %d", code)
	}
	if res := post(t, ts, "/add", url.Values{"kind": {"fact"}, "text": {"A fact"}}); res.StatusCode != 404 || e.HasContent() {
		t.Fatalf("page write accessible: %d", res.StatusCode)
	}
	for _, path := range []string{"/", "/play", "/settings", "/browse"} {
		if code, _, _ := get(t, ts, path); code != 404 {
			t.Fatalf("%s: %d", path, code)
		}
	}
}

func TestDraftDoesNotPublish(t *testing.T) {
	e, ts := setup(t)
	_, tok, err := e.CreateToken("agent:helper", []string{"propose"})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"notes":[{"key":"one","kind":"me/term","fields":{"prompt":"Color of grass","answer":"green","topic":"words.colors"}}]}`
	path := "/api/v1/catalog/agent:helper"
	code, out := api(t, ts, "PUT", path, tok, body)
	if _, err := e.Cat.Note(e.DB, "helper:one"); err == nil {
		t.Fatalf("proposal published immediately: %d %v", code, out)
	}
	if code != 400 {
		t.Fatalf("expected source requirement: %d %v", code, out)
	}
	body = `{"provenance":{"reference":"example:revision-1","reason":"Practice a color","method":"manual"},` + body[1:]
	code, out = api(t, ts, "PUT", path, tok, body)
	if code != 200 || out["status"] != "pending" {
		t.Fatalf("draft: %d %v", code, out)
	}
	if _, err := e.Cat.Note(e.DB, "helper:one"); err == nil {
		t.Fatal("draft leaked into catalog")
	}
	review := "/api/v1/proposals/" + out["id"].(string)
	if code, _ := api(t, ts, "POST", review+"/accept", tok, ""); code != 403 {
		t.Fatalf("self approval: %d", code)
	}
	if code, _ := api(t, ts, "POST", "/api/v1/events", tok, "{}"); code != 403 {
		t.Fatalf("events access: %d", code)
	}
	_, admin, err := e.CreateToken("me", []string{"admin"})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"accept", "withdraw"} {
		if code, out := api(t, ts, "GET", review, admin, ""); code != 200 || out["source"] != "agent:helper" || out["provenance"] == nil {
			t.Fatalf("inspect: %d %v", code, out)
		}
		if code, out := api(t, ts, "POST", review+"/"+action, admin, ""); code != 200 {
			t.Fatalf("%s: %d %v", action, code, out)
		}
		if code, _ := api(t, ts, "POST", review+"/"+action, admin, ""); code != 409 {
			t.Fatalf("repeated %s: %d", action, code)
		}
		n, err := e.Cat.Note(e.DB, "helper:one")
		if err != nil || n.SourceID != "agent:helper" || (n.Status == "active") != (action == "accept") {
			t.Fatalf("note: %+v %v", n, err)
		}
	}
}

func TestAPIAuth(t *testing.T) {
	e, ts := setup(t)
	_, readTok, err := e.CreateToken("script:reader", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	tok, learnTok, _ := e.CreateToken("agent:tutor", []string{"read", "learn"})

	if code, _ := api(t, ts, "GET", "/api/v1/summary", "", ""); code != 401 {
		t.Errorf("no token: %d, want 401", code)
	}
	if code, _ := api(t, ts, "GET", "/api/v1/summary", "br_nope", ""); code != 401 {
		t.Errorf("bad token: %d, want 401", code)
	}
	if code, out := api(t, ts, "GET", "/api/v1/whoami", readTok, ""); code != 200 || out["actor"] != "script:reader" {
		t.Errorf("whoami: %d %v", code, out)
	}
	if code, _ := api(t, ts, "POST", "/api/v1/sessions", readTok, ""); code != 403 {
		t.Errorf("read token started a session: %d, want 403", code)
	}
	if code, _ := api(t, ts, "PATCH", "/api/v1/config", learnTok, `{"session.size": 3}`); code != 403 {
		t.Errorf("learn token changed config: %d, want 403", code)
	}

	code, st := api(t, ts, "POST", "/api/v1/sessions", learnTok, "")
	if code != 200 {
		t.Fatalf("start session: %d %v", code, st)
	}
	sid, _ := st["id"].(string)
	code, cur := api(t, ts, "POST", "/api/v1/sessions/"+sid+"/advance", learnTok, "")
	if code != 200 || cur["done"] != false {
		t.Fatalf("current: %d %v", code, cur)
	}
	if cur["card"] == nil {
		t.Fatal("missing question")
	}
	attempt := cur["attempt_id"].(string)
	path := "/api/v1/sessions/" + sid + "/respond"
	for i, id := range []string{"", "other", attempt, attempt} {
		code, out := api(t, ts, "POST", path, learnTok, `{"action":"skip","attempt_id":"`+id+`"}`)
		want := 409
		if i == 2 {
			want = 200
		}
		if code != want {
			t.Fatalf("respond: %d %v want %d", code, out, want)
		}
	}

	if err := e.RevokeToken(tok.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := api(t, ts, "GET", "/api/v1/whoami", learnTok, ""); code != 401 {
		t.Errorf("revoked token still works: %d", code)
	}
}

func post(t *testing.T, ts *httptest.Server, path string, form url.Values) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

func TestQuestionPrivacy(t *testing.T) {
	e, ts := setup(t)
	_, tok, err := e.CreateToken("script:test", []string{"learn"})
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{"demo.shapes", "demo.map"} {
		s, err := e.StartSessionWith("me", engine.StartOptions{Topic: topic})
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Advance("me", s.ID)
		if err != nil || c == nil {
			t.Fatalf("advance: %v", err)
		}
		path := "/api/v1/sessions/" + s.ID
		_, page, _ := get(t, ts, "/play")
		for _, suffix := range []string{"", "/current"} {
			code, body := api(t, ts, "GET", path+suffix, tok, "")
			raw, _ := json.Marshal(body)
			if code != 200 || strings.Contains(string(raw), "demo:") || strings.Contains(page, "demo:") {
				t.Errorf("%s leaked a stable answer ID", suffix)
			}
		}
		if !strings.Contains(page, `name="attempt_id" value="`+c.Session.AttemptID+`"`) {
			t.Fatal("missing form attempt")
		}
		if topic == "demo.shapes" {
			var answer string
			for i, o := range c.View.Options {
				if o.Value == c.Presented.Expect {
					answer = c.View.Question().Options[i].Value
				}
			}
			if answer == "" {
				t.Fatal("missing answer handle")
			}
			form := url.Values{"attempt_id": {c.Session.AttemptID}, "value": {answer}}
			if res := post(t, ts, "/s/"+s.ID+"/answer", form); res.StatusCode != 200 {
				t.Fatalf("form returned %d", res.StatusCode)
			}
			got, err := session.Get(e.DB, s.ID)
			if err != nil || got.Answered != 0 || got.Correct != 0 || got.AttemptID == c.Session.AttemptID {
				t.Fatalf("practice should advance without tested credit: %+v %v", got, err)
			}
		}
		if c.View.Map != nil && (!strings.Contains(page, "<svg") || c.View.Exercise == "typed" && !strings.Contains(page, "land target")) {
			t.Error("page omitted map stimulus")
		}
	}
}

func TestFocusRound(t *testing.T) {
	e, ts := setup(t)
	const topic = "me.words.colors"
	if _, err := e.QuickAdd("me", "term", map[string]any{"topic": topic, "prompt": "Color of grass", "answer": "green"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Assert("me", topic, "some"); err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	_, body, _ := get(t, ts, "/me")
	if !strings.Contains(body, "Choose a focus") || !strings.Contains(body, `value="me.words.colors"`) || !strings.Contains(body, "Some familiarity") || !strings.Contains(body, "No checks yet") {
		t.Fatal("missing subtopic or starting point")
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("opening progress wrote history")
	}
	if res := post(t, ts, "/session", url.Values{"topic": {topic}}); res.StatusCode != 303 {
		t.Fatal(res.StatusCode)
	}
	st, err := e.OpenSession()
	if err != nil || st.Topic != topic {
		t.Fatal("wrong focus")
	}
	if _, err := e.Respond("me", st.ID, st.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: "green"}}); err != nil {
		t.Fatal(err)
	}
	_, body, _ = get(t, ts, "/me")
	if !strings.Contains(body, "1 check · 1 right") {
		t.Fatal("missing observed result")
	}
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered})
	if err != nil || len(evs) != 1 {
		t.Fatal("expected one answer")
	}
	if err := e.Void("me", evs[0].ID, "correction"); err != nil {
		t.Fatal(err)
	}
	_, body, _ = get(t, ts, "/me")
	if strings.Contains(body, "1 check · 1 right") || !strings.Contains(body, "Some familiarity") {
		t.Fatal("incorrect progress after correction")
	}
}

func TestMapCorrection(t *testing.T) {
	e, ts := setup(t)
	_, page, _ := get(t, ts, "/me")
	if strings.Contains(page, "predicted success 50%") || !strings.Contains(page, "Not tested yet") {
		t.Error("unknown ability presented as a prediction")
	}
	for _, action := range []string{"answer", "reveal"} {
		var c *engine.Shown
		for range 3 {
			st, err := e.StartSessionWith("me", engine.StartOptions{Topic: "demo.map"})
			if err != nil {
				t.Fatal(err)
			}
			for range st.Size {
				c, err = e.Advance("me", st.ID)
				if err != nil {
					t.Fatal(err)
				}
				if c == nil || c.View.Map.Clickable {
					break
				}
				if _, err = e.Respond("me", st.ID, c.Session.AttemptID, engine.Action{Kind: "skip"}); err != nil {
					t.Fatal(err)
				}
			}
			if c != nil && c.View.Map.Clickable {
				break
			}
		}
		if c == nil || !c.View.Map.Clickable {
			t.Fatal("no clickable map")
		}
		form := url.Values{"action": {action}, "attempt_id": {c.Session.AttemptID}}
		if action == "answer" {
			for i, shape := range c.View.Map.Shapes {
				if shape.Value != "" && shape.Value != c.Presented.Expect {
					form.Set("value", c.View.Question().Map.Shapes[i].Value)
					break
				}
			}
		}
		req, _ := http.NewRequest("POST", ts.URL+"/s/"+c.Session.ID+"/answer", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		res, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		body := string(raw)
		if res.StatusCode != 200 || !strings.Contains(body, "land target") || strings.Contains(body, "data-pick") || strings.Contains(body, "demo:") || strings.Contains(body, "land missed") != (action == "answer") {
			t.Fatalf("%s: missing or interactive correction: %.180s", action, body)
		}
	}
	sum, err := e.LearnerSummary()
	if err != nil || sum.AnsweredDay != 0 || sum.Limits.NewToday != 0 {
		t.Fatal("practice or reveal received credit")
	}
}

func TestCardComment(t *testing.T) {
	e, ts := setup(t)
	st, err := e.StartSessionWith("me", engine.StartOptions{Topic: "demo.map"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", st.ID)
	if err != nil || c == nil {
		t.Fatalf("map: %v", err)
	}
	_, page, _ := get(t, ts, "/play")
	if !strings.Contains(page, "Leave a note") || !strings.Contains(page, "fictional") {
		t.Error("missing note action or map context")
	}
	id := c.Session.AttemptID
	path := "/s/" + st.ID + "/comment"
	send := func(attempt, msg string) int {
		return post(t, ts, path, url.Values{"attempt_id": {attempt}, "comment": {msg}}).StatusCode
	}
	if send(id, "   ") != 400 || send(id, strings.Repeat("x", 1001)) != 400 || send(st.ID, "test") != 400 || send(id, "  Hard to read  ") != 200 {
		t.Fatal("comment validation")
	}
	again, _, err := e.Peek(st.ID)
	if err != nil || again == nil || again.Session.AttemptID != id || again.Session.Answered != 0 {
		t.Fatal("comment disturbed question")
	}
	if _, err = e.Respond("me", st.ID, id, engine.Action{Kind: "skip"}); err != nil {
		t.Fatal(err)
	}
	if send(id, "After the answer") != 200 {
		t.Fatal("lost historical context")
	}
	if err := e.Runner.Rebuild(); err != nil {
		t.Fatal(err)
	}
	after, err := session.Get(e.DB, st.ID)
	if err != nil || after.CurrentCard != "" || after.Skipped != 1 || after.Answered != 0 {
		t.Fatalf("replay: %+v %v", after, err)
	}
	code, body, _ := get(t, ts, "/comments.json")
	var notes []ledger.Event
	if code != 200 || json.Unmarshal([]byte(body), &notes) != nil || len(notes) != 2 || notes[0].RefID != id || notes[0].CardID != c.View.CardID || notes[0].SessionID != st.ID || notes[0].Response != "Hard to read" || !strings.Contains(string(notes[0].Data), "fictional") {
		t.Fatalf("bad batch: %.500s", body)
	}
	_, tok, err := e.CreateToken("script:review", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	code, b := api(t, ts, "GET", "/api/v1/events?verb=commented&after="+notes[0].ID, tok, "")
	if code != 200 || len(b["events"].([]any)) != 1 {
		t.Fatalf("cursor: %v", b)
	}
}

func TestTopicRound(t *testing.T) {
	e, ts := setup(t)
	res := post(t, ts, "/session", url.Values{"topic": {"demo.shapes"}})
	if res.StatusCode != 303 || res.Header.Get("Location") != "/play" {
		t.Fatalf("POST /session: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	st, err := e.OpenSession()
	if err != nil || st == nil || st.Topic != "demo.shapes" {
		t.Fatalf("open session = %+v, %v", st, err)
	}
	shown, err := e.Advance("me", st.ID)
	if err != nil || shown == nil {
		t.Fatalf("current: %v", err)
	}
	c, err := e.Cat.Card(e.DB, shown.View.CardID)
	if err != nil {
		t.Fatal(err)
	}
	under := false
	for _, ref := range c.Concepts {
		under = under || strings.HasPrefix(ref.ID, "demo.shapes")
	}
	if !under {
		t.Errorf("topic round showed %s, which is not under demo.shapes", c.ID)
	}
	if res := post(t, ts, "/session", url.Values{"topic": {"no..pe"}}); res.StatusCode != 400 {
		t.Errorf("bad topic: %d", res.StatusCode)
	}
	if latest, err := e.OpenSession(); err != nil || latest == nil || latest.AttemptID != shown.Session.AttemptID {
		t.Fatal("invalid topic closed the active attempt")
	}
}

func TestCoverLayout(t *testing.T) {
	e, ts := setup(t)
	s, err := e.StartSessionWith("me", engine.StartOptions{Topic: "demo.shapes"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := ledger.LastID(e.DB)
	for _, path := range []string{"/", "/?view=list", "/play"} {
		code, body, _ := get(t, ts, path)
		if code != 200 || !strings.Contains(body, "/static/print.css") {
			t.Fatalf("missing design on %s", path)
		}
		if path == "/play" {
			if !strings.Contains(body, c.Session.AttemptID) {
				t.Fatal("lost attempt")
			}
			continue
		}
		for _, value := range []string{"demo.shapes", "demo.planets", "demo.map", "/play", "/thread", "/session", "view="} {
			if !strings.Contains(body, value) {
				t.Fatalf("%s missing %s", path, value)
			}
		}
		if strings.Contains(body, "data-view=\"list\"") != (path != "/") {
			t.Fatal("layout switch ignored")
		}
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("changing layout wrote to history")
	}
}

func TestHomePanels(t *testing.T) {
	e, ts := setup(t)
	server.RegisterPanel(server.Panel{Name: "test-hello", Data: func(*server.Server, *server.HomeCtx) (any, error) { return nil, nil }})
	if _, err := e.SetConfigValue("me", "home.panels", "[today, test-hello, nonsense]"); err != nil {
		t.Fatal(err)
	}
	_, body, _ := get(t, ts, "/")
	if !strings.Contains(body, "<span>answered</span>") {
		t.Errorf("today panel missing")
	}
	if strings.Contains(body, "streak") || strings.Contains(body, "due now") {
		t.Errorf("home counts a debt")
	}
	if strings.Contains(body, "Just one topic") || strings.Contains(body, "A round of everything") {
		t.Errorf("panels left out of home.panels still show")
	}
}

func TestEnvLabel(t *testing.T) {
	t.Setenv("BOREDROOM_ENV", "Dev!")
	_, ts := setup(t)
	_, body, _ := get(t, ts, "/")
	if !strings.Contains(body, `class="env env-dev"`) || !strings.Contains(body, "<title>boredroom DEV</title>") {
		t.Errorf("env badge missing: %.600s", body)
	}
}

// The plain round-size controls save through config history like the
// YAML editor, and refuse values the config would refuse.
func TestQuickSettings(t *testing.T) {
	e, ts := setup(t)
	res := post(t, ts, "/settings/quick", url.Values{"size": {"9"}, "new_per_day": {"30"}})
	if res.StatusCode != 303 || !strings.Contains(res.Header.Get("Location"), "Saved") {
		t.Fatalf("quick save: %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if got := config.Float(e.DB, "session.size"); got != 9 {
		t.Fatalf("session.size = %v", got)
	}
	if got := config.Float(e.DB, "session.new_per_day"); got != 30 {
		t.Fatalf("session.new_per_day = %v", got)
	}
	if evs, _ := ledger.List(e.DB, ledger.Filter{Verb: ledger.ConfigSet}); len(evs) == 0 {
		t.Fatal("quick settings bypassed config history")
	}
	if res := post(t, ts, "/settings/quick", url.Values{"size": {"lots"}}); res.StatusCode != 400 {
		t.Fatalf("bad value accepted: %d", res.StatusCode)
	}
	_, page, _ := get(t, ts, "/settings")
	if !strings.Contains(page, `name="size" min="1" max="50" value="9"`) {
		t.Fatal("settings page doesn't show the saved round size")
	}
}
