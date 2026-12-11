package server_test

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/server"
	"github.com/kylegrover/boredroom/packs"
)

func setup(t *testing.T) (*engine.Engine, *httptest.Server) {
	t.Helper()
	e, err := engine.Open("", packs.FS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	for _, id := range e.Cat.Packs.Builtin() {
		if _, _, err := e.InstallPack(id, "me"); err != nil {
			t.Fatalf("install %s: %v", id, err)
		}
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

func TestPages(t *testing.T) {
	_, ts := setup(t)
	for _, p := range []string{"/", "/me", "/saved", "/settings", "/healthz", "/manifest.webmanifest", "/sw.js", "/static/app.css", "/static/app.js", "/icon-192.png"} {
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
	if !strings.Contains(body, `id="stage"`) {
		t.Errorf("home page has no stage")
	}
	if code, _, _ := get(t, ts, "/packs/world-flags/../../go.mod"); code == 200 {
		t.Errorf("pack asset path escaped its folder")
	}
}

func TestCrossSitePostRefused(t *testing.T) {
	_, ts := setup(t)
	form := url.Values{"direction": {"more"}, "concept": {"geo.flags"}}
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
	code, cur := api(t, ts, "GET", "/api/v1/sessions/"+sid+"/current", learnTok, "")
	if code != 200 || cur["done"] != false {
		t.Fatalf("current: %d %v", code, cur)
	}
	card := cur["card"].(map[string]any)["card_id"].(string)
	if code, out := api(t, ts, "POST", "/api/v1/sessions/"+sid+"/respond", learnTok, `{"card":"`+card+`","action":"skip"}`); code != 200 {
		t.Errorf("respond: %d %v", code, out)
	}
	if code, _ := api(t, ts, "POST", "/api/v1/sessions/"+sid+"/respond", learnTok, `{"card":"`+card+`","action":"skip"}`); code != 409 {
		t.Errorf("stale card: %d, want 409", code)
	}

	if err := e.RevokeToken(tok.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := api(t, ts, "GET", "/api/v1/whoami", learnTok, ""); code != 401 {
		t.Errorf("revoked token still works: %d", code)
	}
}
