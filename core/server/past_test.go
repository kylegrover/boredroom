package server_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestHistoryPage(t *testing.T) {
	e, ts := setup(t)
	if _, body, _ := get(t, ts, "/history"); !strings.Contains(body, "No answers yet") {
		t.Fatal("empty history")
	}
	q, err := e.ThreadOffer()
	if err != nil || q == nil {
		t.Fatal(q, err)
	}
	if _, err := e.AnswerOffer("me", q.Key, "<b>Pluto</b>", false); err != nil {
		t.Fatal(err)
	}
	list, _, err := e.PastAnswers("", 5)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	code, body, _ := get(t, ts, "/history")
	if list[0].Prompt != q.Prompt || !strings.Contains(body, "past-q") {
		t.Fatalf("asked %q, history says %q", q.Prompt, list[0].Prompt)
	}
	if code != 200 || !strings.Contains(body, "you said &lt;b&gt;Pluto") || !strings.Contains(body, list[0].ID) {
		t.Fatal(code, body)
	}
	if res := post(t, ts, "/history/undo", url.Values{"id": {list[0].ID}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.Status)
	}
	if _, body, _ = get(t, ts, "/history"); !strings.Contains(body, "undone, doesn’t count") || strings.Contains(body, "Don’t count this") {
		t.Fatal("undo isn't shown")
	}
	if res := post(t, ts, "/history/undo", url.Values{"id": {list[0].ID}}); res.StatusCode != http.StatusBadRequest {
		t.Fatal("second undo:", res.Status)
	}
	if _, body, _ = get(t, ts, "/me"); !strings.Contains(body, `href="/history"`) {
		t.Fatal("no link from Progress")
	}
}
