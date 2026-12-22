package engine_test

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/engine"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
)

func open(t *testing.T) *engine.Engine {
	t.Helper()
	return openAt(t, "")
}

func openAt(t *testing.T, dir string) *engine.Engine {
	t.Helper()
	e, err := engine.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	clock := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { clock = clock.Add(7 * time.Second); return clock }
	e.Rand = rand.New(rand.NewPCG(1, 2))
	e.Runner.OnCommit = knownEvents(t)
	return e
}

// demoPack is the example pack in the repository; tests import it the way
// anyone imports a pack folder.
const demoPack = "../../examples/packs/demo"

func installAll(t *testing.T, e *engine.Engine) {
	t.Helper()
	if _, st, err := e.InstallPack(demoPack, "me"); err != nil {
		t.Fatalf("install demo: %v", err)
	} else {
		t.Logf("demo: %s", st)
	}
}

// answerRight answers the current card correctly where the engine can tell
// what correct is.
func answerRight(t *testing.T, e *engine.Engine, s *engine.Shown) *engine.Outcome {
	t.Helper()
	a := engine.Action{Kind: "answer"}
	p := s.Presented
	switch s.View.Exercise {
	case "choice", "map":
		q := s.View.Question()
		for i, o := range s.View.Options {
			if o.Value == p.Expect {
				a.Response.Value = q.Options[i].Value
			}
		}
		if s.View.Map != nil {
			for i, shape := range s.View.Map.Shapes {
				if shape.Value == p.Expect {
					a.Response.Value = q.Map.Shapes[i].Value
				}
			}
		}
	case "typed", "cloze":
		a.Response = exercise.Response{Value: catalog.First(p.Expect)}
	case "reveal":
		a.Response = exercise.Response{Self: 3}
	case "order":
		l, err := exercise.Load(e.DB, e.Cat, s.View.CardID)
		if err != nil {
			t.Fatal(err)
		}
		items, _ := l.Note.Fields[l.T.Items].([]any)
		for _, it := range items {
			a.Response.Values = append(a.Response.Values, it.(string))
		}
	case "read":
		a.Kind = "finish"
	case "fact":
		a.Kind = "ack"
	}
	out, err := e.Respond("me", s.Session.ID, s.Session.AttemptID, a)
	if err != nil {
		t.Fatalf("respond to %s (%s): %v", s.View.CardID, s.View.Exercise, err)
	}
	return out
}

func TestSessionsAcrossAllPacks(t *testing.T) {
	e := open(t)
	installAll(t, e)
	if _, err := e.SetConfig("me", map[string]any{"session.new_per_day": 1000.0, "session.daily_due_target": 5000.0}, false); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for i := 0; i < 60; i++ {
		topic := ""
		if i < 2 {
			topic = "demo.map"
		} else if i == 2 {
			topic = "demo.shapes"
		} else if i == 3 {
			// Let the practice cooldown expire before testing mixed eligibility.
			now := e.Now
			e.Now = func() time.Time { return now().Add(3 * time.Hour) }
			sum, err := e.LearnerSummary()
			if err != nil || sum.AnsweredDay != 0 || sum.Limits.NewToday != 0 || dump(t, e)["d_card_memory"] != "" {
				t.Fatalf("practice affected tested history: %+v %v", sum, err)
			}
		}
		s, err := e.StartSessionWith("me", engine.StartOptions{Topic: topic, Via: "test"})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for {
			c, err := e.Advance("me", s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c == nil {
				break
			}
			again, err := e.Advance("me", s.ID)
			if err != nil || again == nil || again.Position != c.Position || again.View.CardID != c.View.CardID {
				t.Fatalf("could not resume unchanged %s card: %v", c.View.Exercise, err)
			}
			n++
			if topic == "" && (c.View.Map != nil || c.View.Prompt.Image != "") {
				t.Fatalf("mixed round got a format example: %s", c.View.CardID)
			}
			seen[c.View.Exercise]++
			out := answerRight(t, e, c)
			if !out.Resolved {
				t.Fatalf("%s not resolved", c.View.CardID)
			}
			if out.Result != nil && out.Result.Correct != nil && !*out.Result.Correct {
				t.Errorf("%s (%s): right answer graded wrong: %+v", c.View.CardID, c.View.Exercise, out.Result)
			}
		}
		if n == 0 && topic == "" {
			break // the demo is small; everything has been seen
		}
		if n > 5 {
			t.Fatalf("session showed %d cards, want at most 5", n)
		}
	}
	t.Logf("exercises seen: %v", seen)
	for _, ex := range []string{"choice", "typed", "map", "reveal", "cloze", "order", "read", "fact"} {
		if seen[ex] == 0 {
			t.Errorf("never saw a %s card", ex)
		}
	}
	sum, err := e.LearnerSummary()
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Subjects) < 3 {
		t.Errorf("summary has %d subjects", len(sum.Subjects))
	}
	for _, s := range sum.Subjects {
		t.Logf("%s %q cards=%d seen=%d ability=%.2f interest=%.2f", s.ID, s.Title, s.Cards, s.Seen, s.Ability, s.Interest)
	}
}

func TestRebuildMatchesIncremental(t *testing.T) {
	e := open(t)
	installAll(t, e)
	for i := 0; i < 4; i++ {
		s, _ := e.StartSession("me", false, "test")
		for {
			c, err := e.Advance("me", s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c == nil {
				break
			}
			if i%2 == 0 {
				answerRight(t, e, c)
			} else if _, err := e.Respond("me", s.ID, c.Session.AttemptID, engine.Action{Kind: "skip"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := e.Steer("me", "demo.planets", "less"); err != nil {
		t.Fatal(err)
	}
	before := dump(t, e)
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	after := dump(t, e)
	for tbl, b := range before {
		if after[tbl] != b {
			t.Errorf("%s differs after rebuild", tbl)
		}
	}
}

func wordBatch() catalog.NoteBatch {
	return catalog.NoteBatch{
		Kinds: []catalog.KindSpec{{
			ID: "helper/word", Version: 1,
			Fields: map[string]catalog.FieldSpec{
				"word":    {Type: "string", Key: true, Primary: true},
				"meaning": {Type: "text"},
			},
			Templates: map[string]catalog.TemplateSpec{
				"recall": {Exercise: "typed", Prompt: "{{meaning}}", Answer: "{{word}}", Concepts: []catalog.ConceptRef{{ID: "demo.colors", Weight: 1}}},
			},
		}},
		Notes: []catalog.NoteIn{{Key: "one", Kind: "helper/word", Fields: map[string]any{"word": "blue", "meaning": "Color of a clear sky"}}},
	}
}

func presentWord(t *testing.T, e *engine.Engine, batch catalog.NoteBatch) *engine.Shown {
	t.Helper()
	if _, err := e.ApplyBatch("agent:helper", "agent:helper", batch); err != nil {
		t.Fatal(err)
	}
	return termRound(t, e)
}

func onlyEvent(t *testing.T, e *engine.Engine, verb string) *ledger.Event {
	t.Helper()
	events, err := ledger.List(e.DB, ledger.Filter{Verb: verb})
	if err != nil || len(events) != 1 {
		t.Fatalf("expected one %s event, got %d: %v", verb, len(events), err)
	}
	return events[0]
}

func TestRebuildAfterCardEdit(t *testing.T) {
	for _, change := range []string{"concept", "weights", "difficulty", "schedule"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			e := openAt(t, dir)
			batch := wordBatch()
			tmpl := batch.Kinds[0].Templates["recall"]
			if change == "weights" {
				tmpl.Concepts = append(tmpl.Concepts, catalog.ConceptRef{ID: "demo.sky", Weight: 2})
				batch.Kinds[0].Templates["recall"] = tmpl
			}
			c := presentWord(t, e, batch)
			if out := answerRight(t, e, c); out.Result == nil || out.Result.Correct == nil || !*out.Result.Correct {
				t.Fatalf("expected a correct answer: %+v", out.Result)
			}
			before := dump(t, e)
			if before["d_concept"] == "" || before["d_card_memory"] == "" {
				t.Fatal("answer did not update skill and memory")
			}

			// Keep the card ID. Only future presentations should use this revision.
			switch change {
			case "concept":
				tmpl.Concepts[0].ID = "demo.sky"
			case "weights":
				tmpl.Concepts[0].Weight = 4
			case "difficulty":
				tmpl.Difficulty = 2
			case "schedule":
				tmpl.Schedule = "once"
			}
			batch.Kinds[0].Version++
			batch.Kinds[0].Templates["recall"] = tmpl
			if _, err := e.ApplyBatch("agent:helper", "agent:helper", batch); err != nil {
				t.Fatal(err)
			}
			check := func(stage string) {
				t.Helper()
				after := dump(t, e)
				if before["card"] == after["card"] && before["card_concept"] == after["card_concept"] {
					t.Fatalf("%s: expected edited catalog", stage)
				}
				for _, table := range []string{"d_concept", "d_card_skill", "d_card_memory"} {
					if after[table] != before[table] {
						t.Errorf("%s: %s changed from %q to %q", stage, table, before[table], after[table])
					}
				}
			}
			check("live")
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e = openAt(t, dir)
			check("reopened")
			if err := e.Runner.Rebuild(); err != nil {
				t.Fatal(err)
			}
			check("model rebuild")
			if err := e.RebuildCatalog(); err != nil {
				t.Fatal(err)
			}
			check("catalog rebuild")
		})
	}
}

func TestEditDuringPresentation(t *testing.T) {
	for _, action := range []string{"resume", "submit"} {
		t.Run(action, func(t *testing.T) {
			e := open(t)
			batch := wordBatch()
			c := presentWord(t, e, batch)
			// Neither the stable ID nor the kind version detects a note edit.
			batch.Notes[0].Fields["meaning"] = "Color of grass"
			batch.Notes[0].Fields["word"] = "green"
			if _, err := e.ApplyBatch("agent:helper", "agent:helper", batch); err != nil {
				t.Fatal(err)
			}
			if action == "submit" {
				_, err := e.Respond("me", c.Session.ID, c.Session.AttemptID, engine.Action{Kind: "answer", Response: exercise.Response{Value: "blue"}})
				if !errors.Is(err, engine.ErrStaleCard) {
					t.Errorf("expected stale card, got %v", err)
				}
			}
			if next, err := e.Advance("me", c.Session.ID); err != nil || next != nil {
				t.Fatalf("changed presentation should be closed, got %v, %v", next, err)
			}
			if onlyEvent(t, e, ledger.Invalidated).RefID != onlyEvent(t, e, ledger.Presented).ID {
				t.Error("invalidation did not reference the presentation")
			}
			if got := dump(t, e); got["d_concept"] != "" || got["d_card_memory"] != "" {
				t.Error("changed presentation affected learning state")
			}
			if next := termRound(t, e); next.Presented.Expect != "green" {
				t.Errorf("new session got %q, want revised answer", next.Presented.Expect)
			}
		})
	}
}

func TestDirectAnswerAfterCardEdit(t *testing.T) {
	e := open(t)
	batch := wordBatch()
	c := presentWord(t, e, batch)
	ev := &ledger.Event{Verb: ledger.Answered, CardID: c.View.CardID, Correct: ledger.Bool(true)}
	ev.SetData(map[string]any{"options": 4, "detail": "kept", "observation_id": "external", "format": "choice", "unaided": true})
	id, err := e.AppendEvent("me", ev)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := ledger.Get(e.DB, id)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err := stored.DataInto(&data); err != nil || data["detail"] != "kept" || data["options"] != 4.0 {
		t.Fatalf("lost answer data: %s, %v", stored.Data, err)
	}
	batch.Kinds[0].Templates["recall"].Concepts[0].ID = "demo.sky"
	if _, err := e.ApplyBatch("agent:helper", "agent:helper", batch); err != nil {
		t.Fatal(err)
	}
	if err := e.Runner.Rebuild(); err != nil {
		t.Fatal(err)
	}
	if got := dump(t, e)["d_concept"]; got != "demo.colors|0.3|1|\n" {
		t.Errorf("wrong credit for four-option answer: %q", got)
	}
	for concept, want := range map[string]int{"demo.colors": 1, "demo.sky": 0} {
		evs, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered, ConceptID: concept})
		if err != nil || len(evs) != want {
			t.Errorf("%s: got %d answers, want %d, err=%v", concept, len(evs), want, err)
		}
	}
	shown, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.Presented, SessionID: c.Session.ID, ConceptID: "demo.colors"})
	if err != nil || len(shown) != 1 {
		t.Errorf("expected the original presentation in this session, got %d: %v", len(shown), err)
	}
	for _, payload := range []string{`{"observation_id":"reserved","assessment":{}}`, `"not an object"`} {
		ev.Data = json.RawMessage(payload)
		if _, err := e.AppendEvent("me", ev); err == nil {
			t.Errorf("accepted invalid direct payload: %s", payload)
		}
	}
}

func TestRebuildWithoutAssessedCard(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	answerRight(t, e, c)
	before := dump(t, e)
	answer := onlyEvent(t, e, ledger.Answered)
	if answer.RefID != onlyEvent(t, e, ledger.Presented).ID {
		t.Fatal("answer did not reference the presentation")
	}
	// Simulate a missing historical batch. Normal withdrawal retains its notes.
	if err := ledger.Append(e.DB, &ledger.Event{Actor: "me", Verb: ledger.Voided, RefID: onlyEvent(t, e, ledger.Proposed).ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	if e.HasContent() {
		t.Fatal("voided batch still in catalog")
	}
	after := dump(t, e)
	for _, table := range []string{"d_concept", "d_card_skill", "d_card_memory"} {
		if before[table] == "" || after[table] != before[table] {
			t.Errorf("lost %s: %q -> %q", table, before[table], after[table])
		}
	}
	if err := e.Void("me", answer.ID, "correct answer"); err != nil {
		t.Fatal(err)
	}
	if got := dump(t, e); got["d_concept"] != "" || got["d_card_memory"] != "" {
		t.Error("voided answer still affects learning state")
	}
}

func TestIncompleteAssessment(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	answerRight(t, e, c)
	before := dump(t, e)
	// Missing inputs must never be inferred from today's catalog.
	bad := &ledger.Event{Actor: "me", Verb: ledger.Answered, V: 3, CardID: c.View.CardID, Correct: ledger.Bool(true),
		Data: json.RawMessage(`{"assessment":{"concepts":[{"id":"demo.colors","weight":1}],"schedule":"srs"}}`)}
	if err := ledger.Append(e.DB, bad); err != nil {
		t.Fatal(err)
	}
	if err := e.Runner.Rebuild(); err == nil {
		t.Fatal("rebuilt an incomplete assessment")
	}
	if after := dump(t, e); after["d_concept"] != before["d_concept"] || after["d_card_memory"] != before["d_card_memory"] {
		t.Error("failed rebuild replaced the last good projections")
	}
}

func TestUnsupportedOutcome(t *testing.T) {
	e := open(t)
	c := presentWord(t, e, wordBatch())
	bad := &ledger.Event{Actor: "me", Verb: ledger.Answered, V: 1, CardID: c.View.CardID, Correct: ledger.Bool(true)}
	if err := ledger.Append(e.DB, bad); err != nil {
		t.Fatal(err)
	}
	if err := e.Runner.Rebuild(); err == nil {
		t.Fatal("replayed unsupported outcome against today's card")
	}
}

func TestUnrecognizedDatabase(t *testing.T) {
	dir := t.TempDir()
	e := openAt(t, dir)
	installAll(t, e)
	if _, err := e.DB.Exec("PRAGMA application_id = 0"); err != nil {
		t.Fatal(err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if reopened, err := engine.Open(dir); err == nil {
		reopened.Close()
		t.Fatal("opened an unmarked database")
	} else if !strings.Contains(err.Error(), "--data") {
		t.Fatalf("expected fresh instance instructions, got %v", err)
	}
}

func dump(t *testing.T, e *engine.Engine) map[string]string {
	t.Helper()
	out := map[string]string{}
	for tbl, q := range map[string]string{
		"source":        `SELECT * FROM source ORDER BY id`,
		"kind":          `SELECT * FROM kind ORDER BY id`,
		"note":          `SELECT * FROM note ORDER BY id`,
		"concept":       `SELECT * FROM concept ORDER BY id`,
		"concept_edge":  `SELECT * FROM concept_edge ORDER BY src,dst,type`,
		"pack_asset":    `SELECT * FROM pack_asset ORDER BY pack,revision,path`,
		"d_config":      `SELECT * FROM d_config ORDER BY key`,
		"card":          `SELECT * FROM card ORDER BY id`,
		"d_card_skill":  `SELECT card_id, difficulty, attempts FROM d_card_skill ORDER BY 1`,
		"card_concept":  `SELECT card_id, concept_id, weight FROM card_concept ORDER BY 1,2`,
		"d_card_memory": `SELECT card_id, due, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, state, last_review, last_rating FROM d_card_memory ORDER BY 1`,
		"d_concept":     `SELECT concept_id, round(ability,6), attempts FROM d_concept_skill ORDER BY 1`,
		"d_interest":    `SELECT concept_id, base, delta, off FROM d_interest ORDER BY 1`,
		"d_session":     `SELECT * FROM d_session ORDER BY 1`,
	} {
		rows, err := e.DB.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		s := ""
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			for _, v := range vals {
				s += toS(v) + "|"
			}
			s += "\n"
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		out[tbl] = s
	}
	return out
}

func toS(v any) string {
	switch x := v.(type) {
	case nil:
		return "nil"
	case []byte:
		return string(x)
	default:
		return fmtAny(x)
	}
}

func TestNewCardsCappedPerDay(t *testing.T) {
	e := open(t)
	installAll(t, e)
	if _, err := e.SetConfig("me", map[string]any{"session.new_per_day": 3.0}, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		s, err := e.StartSession("me", false, "test")
		if err != nil {
			t.Fatal(err)
		}
		for {
			c, err := e.Advance("me", s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c == nil {
				break
			}
			answerRight(t, e, c)
		}
	}
	// A hinted cloze can be presented as new without scheduling a review.
	var scheduled int
	if err := e.DB.QueryRow("SELECT count(*) FROM d_card_memory WHERE due IS NOT NULL").Scan(&scheduled); err != nil {
		t.Fatal(err)
	}
	sum, err := e.LearnerSummary()
	if err != nil || scheduled != 3 || sum.Limits.NewToday != scheduled || sum.Limits.AllowedNew != 0 {
		t.Fatalf("scheduled=%d, summary=%+v, err=%v", scheduled, sum, err)
	}
}

func TestVoidRebuildsModel(t *testing.T) {
	e := open(t)
	installAll(t, e)
	s, _ := e.StartSession("me", false, "test")
	c, err := e.Advance("me", s.ID)
	if err != nil || c == nil {
		t.Fatal("no card", err)
	}
	answerRight(t, e, c)
	before, _ := e.LearnerSummary()
	evs, err := ledger.List(e.DB, ledger.Filter{Verb: ledger.Answered})
	if err != nil || len(evs) == 0 {
		t.Fatalf("no answered event: %v", err)
	}
	if err := e.Void("me", evs[0].ID, "test"); err != nil {
		t.Fatal(err)
	}
	after, _ := e.LearnerSummary()
	if after.AnsweredDay != before.AnsweredDay-1 {
		t.Errorf("answered today %d -> %d after a void", before.AnsweredDay, after.AnsweredDay)
	}
}

// TestNoPacks checks the engine is useful with nothing imported: content
// added at runtime, by you or by an agent defining its own kind, is learned
// like anything else.
func TestNoPacks(t *testing.T) {
	e := open(t)
	if e.HasContent() {
		t.Fatal("a fresh instance should have no cards")
	}
	s, err := e.StartSession("me", false, "test")
	if err != nil {
		t.Fatal(err)
	}
	if c, err := e.Advance("me", s.ID); err != nil || c != nil {
		t.Fatalf("empty instance showed %v, %v", c, err)
	}
	if _, err := e.QuickAdd("me", "term", map[string]any{"prompt": "Largest planet?", "answer": "Jupiter", "aliases": []any{"Jove"}}); err != nil {
		t.Fatal(err)
	}
	batch := wordBatch()
	batch.Kinds[0].Templates["recall"].Concepts[0].ID = "words.rare"
	batch.Concepts = []catalog.Concept{{ID: "words", Title: "Words"}}
	batch.Notes = []catalog.NoteIn{
		{Kind: "helper/word", Fields: map[string]any{"word": "petrichor", "meaning": "The smell of rain on dry ground"}},
		{Kind: "helper/word", Fields: map[string]any{"word": "susurrus", "meaning": "A soft whispering sound"}},
	}
	st, err := e.ApplyBatch("agent:helper", "agent:helper", batch)
	if err != nil {
		t.Fatal(err)
	}
	if st.Cards != 2 {
		t.Fatalf("agent batch made %d cards, want 2", st.Cards)
	}
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		s, err := e.StartSession("me", true, "test")
		if err != nil {
			t.Fatal(err)
		}
		for {
			c, err := e.Advance("me", s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c == nil {
				break
			}
			seen[c.View.CardID] = true
			if out := answerRight(t, e, c); out.Result == nil || out.Result.Correct == nil || !*out.Result.Correct {
				t.Errorf("%s: right answer graded wrong: %+v", c.View.CardID, out.Result)
			}
		}
	}
	if len(seen) != 3 {
		t.Errorf("saw %d cards, want 3: %v", len(seen), seen)
	}
	// The catalog rebuilds from the ledger alone: no pack folder needed.
	if err := e.RebuildCatalog(); err != nil {
		t.Fatal(err)
	}
	if !e.HasContent() {
		t.Error("rebuild lost the runtime content")
	}
}
