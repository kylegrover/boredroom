package engine_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/ledger"
)

func TestReviewedThread(t *testing.T) {
	e := open(t)
	installAll(t, e)
	// Finish the built-in offers without earning credit. A helper can suggest
	// a related question, but neither a proposal nor a rejection may enroll it.
	for range 2 {
		q, err := e.ThreadOffer()
		if err != nil || q == nil {
			t.Fatal(q, err)
		}
		if _, err = e.AnswerOffer("me", q.Key, "", true); err != nil {
			t.Fatal(err)
		}
	}
	d := draftNotes("outer")
	d.Provenance.Reason = "Another planet with an unusual rotation"
	d.Notes[0].Kind = "demo/planet"
	d.Notes[0].Fields = map[string]any{"key": "outer", "name": "Uranus", "clue": "An ice giant spinning almost on its side.", "explanation": "Its axis is tilted by about 98 degrees.", "detour": "How long is a summer?", "reading": "One season lasts roughly 21 Earth years."}
	for _, action := range []string{"reject", "accept"} {
		p, err := e.SubmitDraft("agent:helper", d)
		if err != nil {
			t.Fatal(err)
		}
		if q, err := e.ThreadOffer(); err != nil || q != nil {
			t.Fatal("pending content offered", q, err)
		}
		if _, err = e.ReviewDraft("me", p.ID, action); err != nil {
			t.Fatal(err)
		}
		if err = e.RebuildCatalog(); err != nil {
			t.Fatal(err)
		}
		q, err := e.ThreadOffer()
		if err != nil {
			t.Fatal(err)
		}
		if action == "reject" {
			if q != nil {
				t.Fatal("rejected content offered")
			}
			continue
		}
		if q == nil || !strings.Contains(q.Prompt, "ice giant") {
			t.Fatal("accepted question missing")
		}
		if sum, err := e.LearnerSummary(); err != nil || sum.Limits.NewToday != 0 {
			t.Fatal("publication created a review", err)
		}
		a, err := e.AnswerOffer("me", q.Key, "Uranus", false)
		if err != nil || !a.Right() {
			t.Fatal(a, err)
		}
		if _, err = e.StepThread("me", a.ID, "save"); err != nil {
			t.Fatal(err)
		}
		if _, err = e.ReviewDraft("me", p.ID, "withdraw"); err != nil {
			t.Fatal(err)
		}
		if err = e.RebuildCatalog(); err != nil {
			t.Fatal(err)
		}
		if r, err := e.StepThread("me", a.ID, "read"); err != nil || !strings.Contains(r.Reading, "21 Earth years") {
			t.Fatal(r, err)
		}
		if sum, err := e.LearnerSummary(); err != nil || sum.AnsweredDay != 1 || sum.CorrectDay != 1 {
			t.Fatal("withdrawal erased the observation", err)
		}
	}
}

func TestThreadRevealCooldown(t *testing.T) {
	e := open(t)
	b := wordBatch()
	k := &b.Kinds[0]
	k.Fields["reading"] = catalog.FieldSpec{Type: "text"}
	k.Fields["detour"] = catalog.FieldSpec{Type: "string"}
	b.Notes[0].Fields["reading"] = "Air scatters short wavelengths more strongly."
	b.Notes[0].Fields["detour"] = "Why does the sky change at sunset?"
	if _, err := e.ApplyBatch("me", "agent:helper", b); err != nil {
		t.Fatal(err)
	}
	q, err := e.ThreadOffer()
	if err != nil || q == nil {
		t.Fatal(q, err)
	}
	if _, err = e.AnswerOffer("me", q.Key, "", true); err != nil {
		t.Fatal(err)
	}
	s, err := e.StartSession("me", false, "mixed")
	if err != nil {
		t.Fatal(err)
	}
	if c, err := e.Advance("me", s.ID); err != nil || c != nil {
		t.Fatalf("just-revealed answer offered for immediate credit: %+v %v", c, err)
	}
	now := e.Now().Add(3 * time.Hour)
	e.Now = func() time.Time { return now }
	s, err = e.StartSession("me", false, "mixed")
	if err != nil {
		t.Fatal(err)
	}
	if c, err := e.Advance("me", s.ID); err != nil || c == nil {
		t.Fatalf("target never returned: %v", err)
	}
}

func TestThreadEligibility(t *testing.T) {
	e := open(t)
	if q, err := e.ThreadOffer(); err != nil || q != nil {
		t.Fatal(q, err)
	}
	installAll(t, e)
	q, err := e.ThreadOffer()
	if err != nil || q == nil {
		t.Fatal(q, err)
	}
	if err := e.Steer("me", "demo.planets", "off"); err != nil {
		t.Fatal(err)
	}
	if q, err := e.ThreadOffer(); err != nil || q != nil {
		t.Fatal("muted topic offered", q, err)
	}
	before, _ := ledger.LastID(e.DB)
	if _, err = e.AnswerOffer("me", q.Key, "Venus", false); !errors.Is(err, engine.ErrThreadChanged) {
		t.Fatal(err)
	}
	if after, _ := ledger.LastID(e.DB); after != before {
		t.Fatal("stale offer wrote events")
	}
}

func TestThreadMixedHistory(t *testing.T) {
	e := open(t)
	installAll(t, e)
	now := e.Now()
	e.Now = func() time.Time { return now }
	q, err := e.ThreadOffer()
	if err != nil || q == nil {
		t.Fatal(q, err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := e.AnswerOffer("me", q.Key, "Venus", false); results <- err }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, engine.ErrThreadChanged) {
		t.Fatal(first, second)
	}
	ev := onlyEvent(t, e, ledger.Answered)
	if ev.LatencyMS != nil || ev.SessionID != "" || ev.CardID != "demo:venus#from-clue" {
		t.Fatalf("bad answer: %+v", ev)
	}
	now = now.AddDate(0, 0, 60)
	s, err := e.StartSession("me", false, "mixed")
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil || c.Pool != "due" || c.View.CardID != ev.CardID {
		t.Fatalf("mixed round didn't resume target: %+v %v", c, err)
	}
	other, err := e.ThreadOffer()
	if err != nil || other == nil || other.Prompt == q.Prompt {
		t.Fatal("open target duplicated", other, err)
	}
	a, err := e.AnswerOffer("me", other.Key, "", true)
	if err != nil || a.Correct != nil || !strings.EqualFold(a.Answer, "Mars") {
		t.Fatal(a, err)
	}
	active, err := e.OpenSession()
	if err != nil || active == nil || active.AttemptID != c.Session.AttemptID {
		t.Fatal("detour displaced round")
	}
	answerRight(t, e, c)
	var reps int
	if err := e.DB.QueryRow(`SELECT reps FROM d_card_memory WHERE card_id=?`, ev.CardID).Scan(&reps); err != nil || reps != 2 {
		t.Fatal(reps, err)
	}
}
