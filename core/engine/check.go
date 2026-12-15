package engine

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/exercise"
)

// A Finding is one result of checking a pack folder. Rule IDs are stable so
// generators and scripts can filter on them; messages may change.
type Finding struct {
	Severity string `json:"severity"` // error | warning
	Rule     string `json:"rule"`
	Card     string `json:"card,omitempty"`
	Note     string `json:"note,omitempty"`
	Message  string `json:"message"`
}

// CheckReport is the outcome of CheckPack.
type CheckReport struct {
	Pack     string        `json:"pack"`
	Version  string        `json:"version"`
	Stats    catalog.Stats `json:"stats"`
	Cards    int           `json:"cards"`
	Findings []Finding     `json:"findings"`
}

// Errors counts findings that must be fixed before installing.
func (r *CheckReport) Errors() int {
	n := 0
	for _, f := range r.Findings {
		if f.Severity == "error" {
			n++
		}
	}
	return n
}

func (r *CheckReport) add(sev, rule, card, note, msg string, args ...any) {
	r.Findings = append(r.Findings, Finding{sev, rule, card, note, fmt.Sprintf(msg, args...)})
}

// CheckPack imports a pack folder into a fresh in-memory instance, then runs
// every active card through the same Prepare, Render and Grade code play
// uses. It never opens a data folder. against, when set, is another folder
// (usually the installed revision) imported first, so the check sees the
// same update the real import would, including retirements.
//
// A load or import failure is returned as an error; problems with
// individual cards are findings.
func CheckPack(dir, against string) (*CheckReport, error) {
	e, err := Open("")
	if err != nil {
		return nil, err
	}
	defer e.Close()
	clock := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { clock = clock.Add(time.Second); return clock }
	e.Rand = rand.New(rand.NewPCG(7, 11))
	if against != "" {
		if _, _, err := e.InstallPackWith(against, "me", InstallOptions{AllowRetire: true}); err != nil {
			return nil, fmt.Errorf("previous revision %s: %w", against, err)
		}
	}
	p, st, err := e.InstallPackWith(dir, "me", InstallOptions{AllowRetire: true})
	if err != nil {
		return nil, err
	}
	r := &CheckReport{Pack: p.Manifest.ID, Version: p.Manifest.Version, Stats: st, Findings: []Finding{}}
	if st.Retired > 0 {
		r.add("warning", "retires-notes", "", "", "this revision would retire %d notes of the previous one; installing needs --allow-retire", st.Retired)
	}
	if len(p.Batch.Notes) == 0 {
		r.add("warning", "empty-pack", "", "", "notes.jsonl has no notes")
	}
	rows, err := e.DB.Query(`SELECT c.id FROM card c JOIN note n ON n.id=c.note_id
		WHERE n.source_id=? AND c.status='active' ORDER BY c.id`, "pack:"+p.Manifest.ID)
	if err != nil {
		return nil, err
	}
	var cards []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		cards = append(cards, id)
	}
	rows.Close()
	r.Cards = len(cards)
	for _, id := range cards {
		e.checkCard(r, id)
	}
	e.checkAnswerCollisions(r, cards)
	slices.SortStableFunc(r.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Severity, b.Severity), cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Card, b.Card))
	})
	return r, nil
}

// checkCard prepares, renders and grades one card in each format it offers.
func (e *Engine) checkCard(r *CheckReport, id string) {
	l, err := exercise.Load(e.DB, e.Cat, id)
	if err != nil {
		r.add("error", "card-load", id, "", "%v", err)
		return
	}
	note := l.Note.ID
	for _, format := range l.T.FormatList() {
		p, err := exercise.Prepare(e.DB, e.Cat, l, format, e.Rand)
		if err != nil {
			r.add("error", "card-prepare", id, note, "%s: %v", format, err)
			continue
		}
		v, err := exercise.Render(e.DB, e.Cat, l, p)
		if err != nil {
			r.add("error", "card-render", id, note, "%s: %v", format, err)
			continue
		}
		ex := p.ExerciseFor(l.T)
		if v.Title == "" && v.Prompt.Text == "" && v.Prompt.Image == "" && v.ClozeBefore == "" && v.ClozeAfter == "" && ex != "order" && ex != "map" {
			r.add("error", "empty-prompt", id, note, "%s: nothing to show", ex)
		}
		switch ex {
		case "choice", "map":
			if len(p.Options) > 0 && len(p.Options) < 2 {
				r.add("error", "too-few-options", id, note, "%s: only %d option", ex, len(p.Options))
			} else if l.T.Options != nil && l.T.Options.N > 0 && len(p.Options) < l.T.Options.N {
				r.add("warning", "few-options", id, note, "%s: %d of %d options (not enough distinct notes of this kind)", ex, len(p.Options), l.T.Options.N)
			}
			if p.Mode == "locate" {
				continue // clicking a shape on the map; nothing to type
			}
			e.selfGrade(r, l, p, exercise.Response{Value: p.Expect}, id, note, ex)
		case "typed", "cloze":
			if strings.TrimSpace(p.Expect) == "" {
				r.add("error", "no-answer", id, note, "%s: empty answer", ex)
				continue
			}
			for _, a := range catalog.Alternatives(p.Expect) {
				e.selfGrade(r, l, p, exercise.Response{Value: a}, id, note, ex)
			}
			if ex == "typed" && v.Map == nil { // a highlighted map is the real cue
				leak(r, v, p.Expect, id, note)
			}
		case "order":
			items := make([]string, 0, len(p.Items))
			for _, it := range l.Note.Fields[l.T.Items].([]any) {
				items = append(items, fmt.Sprint(it))
			}
			e.selfGrade(r, l, p, exercise.Response{Values: items}, id, note, ex)
		}
	}
}

// selfGrade: the grader must accept every answer the card itself gives.
func (e *Engine) selfGrade(r *CheckReport, l *exercise.Loaded, p *exercise.Presented, resp exercise.Response, id, note, ex string) {
	res, err := exercise.Grade(e.DB, e.Cat, l, p, resp)
	if err != nil {
		r.add("error", "grade-error", id, note, "%s: %v", ex, err)
		return
	}
	if res.Correct == nil || !*res.Correct {
		given := resp.Value
		if given == "" {
			given = strings.Join(resp.Values, " → ")
		}
		r.add("error", "rejects-own-answer", id, note, "%s: grading rejects the card's own answer %q", ex, given)
	}
}

// leak warns when a typed card's prompt or title contains its answer.
func leak(r *CheckReport, v *exercise.View, expect, id, note string) {
	shown := strings.ToLower(v.Title + " " + v.Prompt.Text + " " + v.Hint)
	for _, a := range catalog.Alternatives(expect) {
		a = strings.ToLower(strings.TrimSpace(a))
		if len([]rune(a)) >= 4 && containsWord(shown, a) {
			r.add("warning", "answer-in-prompt", id, note, "the prompt shows the answer %q", a)
			return
		}
	}
}

func containsWord(s, w string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		j += i
		before := j == 0 || !isWordByte(s[j-1])
		after := j+len(w) == len(s) || !isWordByte(s[j+len(w)])
		if before && after {
			return true
		}
		i = j + 1
	}
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b >= 0x80
}

// checkAnswerCollisions warns when two typed cards of the same template show
// the same prompt but expect different answers: the learner can't tell
// which one is wanted. Different prompts sharing an answer are fine
// (saber and conocer both mean "to know").
func (e *Engine) checkAnswerCollisions(r *CheckReport, cards []string) {
	type key struct{ kind, tmpl, prompt string }
	seen := map[key][]string{}
	for _, id := range cards {
		l, err := exercise.Load(e.DB, e.Cat, id)
		if err != nil || l.T.Exercise != "typed" || l.T.Map != nil {
			continue // a map card's highlighted shape tells the cards apart
		}
		v, err := exercise.Render(e.DB, e.Cat, l, &exercise.Presented{Exercise: "typed"})
		if err != nil || v.Prompt.Image != "" {
			continue
		}
		k := key{l.Kind.ID, l.Card.Template, strings.ToLower(strings.TrimSpace(v.Title + "|" + v.Prompt.Text))}
		seen[k] = append(seen[k], id)
	}
	for k, ids := range seen {
		if len(ids) > 1 {
			slices.Sort(ids)
			r.add("warning", "same-prompt", ids[0], "", "%d cards of %s#%s show the same prompt %q: %s", len(ids), k.kind, k.tmpl, strings.TrimPrefix(k.prompt, "|"), strings.Join(ids, ", "))
		}
	}
}

// ErrCheckFailed means a check found errors.
var ErrCheckFailed = errors.New("pack check found errors")
