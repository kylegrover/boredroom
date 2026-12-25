package session

import (
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/plugins/elo"
	"github.com/kylegrover/boredroom/plugins/fsrs"
	"github.com/kylegrover/boredroom/plugins/interest"
)

// Pick is the composer's choice for the next card, with the reason.
type Pick struct {
	CardID string
	Pool   string // due | new | light | early | reminder | practice | learn | recall
	Format string
}

type cand struct {
	id             string
	kind, template string
	schedule       string
	prior          float64
	concepts       []catalog.ConceptRef
	due            int64
	last           int64 // last review, unix ms
	hasMem         bool
	done           bool
	retr           float64
}

// Limits reports the daily new-card metering.
type Limits struct {
	NewToday    int `json:"new_today"`
	NewPerDay   int `json:"new_per_day"`
	TomorrowDue int `json:"tomorrow_due"`
	DueTarget   int `json:"due_target"`
	AllowedNew  int `json:"allowed_new"`
	NewLeft     int `json:"-"` // of the daily cap alone
	DueNow      int `json:"due_now"`
}

// DayStart returns the start of the day containing t in the configured zone.
func DayStart(x ledger.Execer, t time.Time) time.Time {
	loc := config.Location(x)
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
}

// ComputeLimits works out how many new cards may still be introduced today.
// NewLeft is what remains of new_per_day; rounds use it. AllowedNew also stops
// at the daily due target; the single question on the home page uses that.
func ComputeLimits(x ledger.Execer, now time.Time) (Limits, error) {
	var l Limits
	day := DayStart(x, now)
	endTomorrow := day.AddDate(0, 0, 2).UnixMilli()
	if err := x.QueryRow(`SELECT count(*) FROM (SELECT card_id, min(ts) AS first FROM event
		WHERE verb='answered' AND json_extract(data,'$.scheduler.profile.policy') IN ('srs/v1','srs/v2')
    AND card_id IS NOT NULL AND `+ledger.Live+` GROUP BY card_id)
    WHERE first >= ? AND first < ?`, day.UnixMilli(), day.AddDate(0, 0, 1).UnixMilli()).Scan(&l.NewToday); err != nil {
		return l, err
	}
	if err := x.QueryRow(`SELECT count(*) FROM d_card_memory m JOIN card c ON c.id=m.card_id
		WHERE c.status='active' AND m.due IS NOT NULL AND m.due < ? AND m.state <> ?`, endTomorrow, fsrs.StateDone).Scan(&l.TomorrowDue); err != nil {
		return l, err
	}
	if err := x.QueryRow(`SELECT count(*) FROM d_card_memory m JOIN card c ON c.id=m.card_id
		WHERE c.status='active' AND m.due IS NOT NULL AND m.due <= ? AND m.state <> ?`, now.UnixMilli(), fsrs.StateDone).Scan(&l.DueNow); err != nil {
		return l, err
	}
	l.NewPerDay = int(config.Float(x, "session.new_per_day"))
	l.DueTarget = int(config.Float(x, "session.daily_due_target"))
	l.NewLeft = max(0, l.NewPerDay-l.NewToday)
	l.AllowedNew = max(0, min(l.NewLeft, l.DueTarget-l.TomorrowDue))
	return l, nil
}

// Next chooses the next card for a session, or returns nil when the session
// is full or nothing is left to show.
func Next(x ledger.Execer, cat *catalog.Catalog, s *State, now time.Time, rnd *rand.Rand) (*Pick, error) {
	if s.Shown >= s.Size {
		return nil, nil
	}
	// Cards already in this session, how many came from each pool, and the
	// subject of the last one.
	shown := map[string]bool{}
	pools := map[string]int{}
	lastSubject := ""
	rows, err := x.Query(`SELECT e.card_id, coalesce((SELECT concept_id FROM card_concept cc WHERE cc.card_id=e.card_id ORDER BY cc.weight DESC, cc.concept_id LIMIT 1),''),
		coalesce(json_extract(e.data,'$.pool'),'')
		FROM event e WHERE e.session_id=? AND e.verb='presented' ORDER BY e.id`, s.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, c, pool string
		if err := rows.Scan(&id, &c, &pool); err != nil {
			rows.Close()
			return nil, err
		}
		shown[id] = true
		pools[pool]++
		lastSubject = catalog.Subject(c)
	}
	rows.Close()
	// Avoid immediate retries after a skip or seeing the answer.
	recent := map[string]bool{}
	rows, err = x.Query(`SELECT DISTINCT card_id FROM event WHERE (verb='revealed' OR (verb='skipped' AND `+ledger.Live+`) OR (verb='answered' AND json_extract(data,'$.evidence.purpose') IN ('detour','practice','learn','recall'))) AND ts >= ? AND card_id IS NOT NULL`,
		now.Add(-2*time.Hour).UnixMilli())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		rows.Scan(&id)
		recent[id] = true
	}
	rows.Close()

	// A mixed round never fills up with a card answered moments ago.
	rested := map[string]bool{}
	rows, err = x.Query(`SELECT DISTINCT card_id FROM event WHERE verb='answered' AND ts >= ? AND card_id IS NOT NULL`, now.Add(-2*time.Hour).UnixMilli())
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		rested[id] = true
	}
	rows.Close()

	played, err := gamePractice(x, now)
	if err != nil {
		return nil, err
	}
	learnFirst := config.Strings(x, "session.learn_first")
	var met map[string]bool
	if len(learnFirst) > 0 {
		if met, err = Met(x); err != nil {
			return nil, err
		}
	}
	missed, err := gameMisses(x, now)
	if err != nil {
		return nil, err
	}
	cands, err := loadCandidates(x, now)
	if err != nil {
		return nil, err
	}
	// A topic session only draws from that topic, and may go past the daily
	// new-card limit: choosing a topic is asking for more of it.
	extra := s.Extra
	sets, complete, err := discoveryState(x)
	if err != nil {
		return nil, err
	}
	discovery := false
	if s.Topic != "" {
		for _, d := range sets {
			if d.ID == s.Topic {
				discovery = true
				break
			}
		}
		extra = true
		for id, c := range cands {
			if !c.under(s.Topic) || discovery && c.schedule != "once" {
				delete(cands, id)
			}
		}
	}
	skill, err := elo.Load(x)
	if err != nil {
		return nil, err
	}
	intr, err := interest.Load(x)
	if err != nil {
		return nil, err
	}
	prereqs, err := loadPrereqs(x)
	if err != nil {
		return nil, err
	}
	limits, err := ComputeLimits(x, now)
	if err != nil {
		return nil, err
	}
	band := config.Floats(x, "session.target_success")
	lo, hi := 0.70, 0.85
	if len(band) == 2 {
		lo, hi = band[0], band[1]
	}
	lightShown := false
	for id := range shown {
		if c, ok := cands[id]; ok && c.schedule == "once" {
			lightShown = true
		}
	}

	type scored struct {
		c       *cand
		score   float64
		p       float64
		subject string
		format  string
	}
	prefs := config.Formats(x)
	counts := map[[2]string]int{}
	var due, fresh, light, early, reminders, practice, lesson []scored
	les, err := loadLessons(x, s.ID)
	if err != nil {
		return nil, err
	}
	// Vary the subject taught when several are listed.
	turn := map[string]float64{}
	for _, t := range learnFirst {
		turn[t] = rnd.Float64()
	}
	self, err := selfReminders(x, DayStart(x, now))
	if err != nil {
		return nil, err
	}
	nowMS := now.UnixMilli()
	for _, c := range cands {
		if shown[c.id] || recent[c.id] || intr.Flagged(c.id) || c.done || complete[c.id] {
			continue
		}
		// Leave due dates intact. Defer a recently primed note in either direction.
		at, practiced := played[c.id]
		if practiced && at >= now.Add(-GameCooldown).UnixMilli() {
			continue
		}
		w := intr.CardWeight(c.concepts)
		if w <= 0 {
			continue
		}
		k, err := cat.Kind(x, c.kind)
		if err != nil {
			return nil, err
		}
		tmpl := k.Templates[c.template]
		sc := scored{c: c, subject: subjectOf(c)}
		if tmpl.PracticeOnly {
			if s.Topic != "" {
				sc.score = rnd.Float64()
				practice = append(practice, sc)
			}
			continue
		}
		switch {
		case c.hasMem && c.due <= nowMS:
			sc.score = float64(nowMS - c.due) // most overdue first
			due = append(due, sc)
		case c.hasMem && !c.done && c.schedule == "srs" && missed[c.id] > c.last:
			// Missed in a game since its last review: check it for real now,
			// behind anything actually overdue. This is a graded review, so
			// it counts; the game miss itself never touched memory.
			sc.score = -float64(nowMS - missed[c.id])
			due = append(due, sc)
		case c.schedule == "once" && !c.hasMem:
			sc.score = w + rnd.Float64()*0.3
			light = append(light, sc)
		case !c.hasMem:
			// Taught before tested: a lesson here or Learn a batch
			// introduces these. A lesson needs an answer to type.
			if tmpl.GameDeck != "" && c.schedule == "srs" && !met[c.id] {
				if i := slices.IndexFunc(learnFirst, c.under); i >= 0 {
					if tmpl.Exercise == "typed" && (limits.NewLeft > 0 || extra) {
						// One subject, easiest first, then by interest.
						sc.score = 100*turn[learnFirst[i]] - c.prior + 0.2*w + rnd.Float64()*0.2
						lesson = append(lesson, sc)
					}
					continue
				}
			}
			if !prereqsMet(c, prereqs, skill) {
				continue
			}
			sc.format = exercise.ChooseFormat(prefs, &catalog.Card{Concepts: c.concepts}, tmpl, rnd)
			if sc.format == "reveal" && tmpl.Exercise == "reveal" && c.schedule == "srs" {
				if at, ok := self[c.id]; ok {
					if at <= nowMS {
						sc.score = float64(nowMS - at)
						reminders = append(reminders, sc)
					}
					continue
				}
			}
			if c.schedule == "srs" && (tmpl.GradingFor(sc.format) == "none" || sc.format == "reveal") {
				sc.score = w
				light = append(light, sc)
				continue
			}
			if c.schedule == "srs" && limits.NewLeft == 0 && !extra {
				continue
			}
			options := 0
			if sc.format == "choice" || sc.format == "map" && tmpl.Map != nil && tmpl.Map.Mode == "identify" {
				key := [2]string{c.kind, c.template}
				var ok bool
				if options, ok = counts[key]; !ok {
					notes, err := cat.NotesOfKind(x, c.kind)
					if err != nil {
						return nil, err
					}
					options = exercise.OptionCount(notes, tmpl)
					counts[key] = options
				}
			}
			sc.p = skill.Predict(c.id, c.prior, c.concepts, options)
			// Closeness to the target band: 1 inside it, falling off outside.
			dist := 0.0
			if sc.p < lo {
				dist = lo - sc.p
			} else if sc.p > hi {
				dist = sc.p - hi
			}
			sc.score = w*math.Exp(-8*dist) + rnd.Float64()*0.15
			if practiced && tmpl.GameDeck != "" {
				sc.score += 0.35 * w
			}
			fresh = append(fresh, sc)
		case c.hasMem && c.retr >= 0 && (extra || !rested[c.id]):
			sc.score = 1 - c.retr // lowest recall first
			sc.p = c.retr
			early = append(early, sc)
		}
	}
	byScore := func(l []scored) {
		sort.Slice(l, func(i, j int) bool {
			if l[i].score != l[j].score {
				return l[i].score > l[j].score
			}
			return l[i].c.id < l[j].c.id
		})
	}
	byScore(lesson)
	byScore(reminders)
	byScore(due)
	byScore(fresh)
	// New cards are chosen subject first, so one subject that is going well
	// does not crowd out the rest: draw a subject in proportion to your
	// interest in it, then take its best card for the target band.
	pickFresh := func(l []scored, last string, rnd *rand.Rand) *Pick {
		if len(l) == 0 {
			return nil
		}
		best := map[string]scored{}
		weight := map[string]float64{}
		var subjects []string
		for _, c := range l { // l is sorted, so the first seen is the best
			if _, ok := best[c.subject]; !ok {
				best[c.subject] = c
				subjects = append(subjects, c.subject)
			}
			if w := intr.CardWeight(c.c.concepts); w > weight[c.subject] {
				weight[c.subject] = w
			}
		}
		sort.Strings(subjects)
		if len(subjects) > 1 {
			kept := subjects[:0]
			for _, sub := range subjects {
				if sub != last {
					kept = append(kept, sub)
				}
			}
			subjects = kept
		}
		total := 0.0
		for _, sub := range subjects {
			total += weight[sub]
		}
		r := rnd.Float64() * total
		chosen := subjects[len(subjects)-1]
		for _, sub := range subjects {
			if r < weight[sub] {
				chosen = sub
				break
			}
			r -= weight[sub]
		}
		c := best[chosen]
		return &Pick{CardID: c.c.id, Pool: "new", Format: c.format}
	}
	byScore(light)
	byScore(early)
	// Interleave: prefer a card whose subject differs from the last one,
	// looking a little way down the list.
	pick := func(l []scored, pool string) *Pick {
		if len(l) == 0 {
			return nil
		}
		chosen := l[0]
		for _, c := range l[:min(len(l), 8)] {
			if c.subject != lastSubject {
				chosen = c
				break
			}
		}
		return &Pick{CardID: chosen.c.id, Pool: pool, Format: chosen.format}
	}
	left := s.Size - s.Shown
	recall := func() *Pick {
		for _, id := range les.pending {
			if _, ok := cands[id]; ok && !intr.Flagged(id) {
				return &Pick{CardID: id, Pool: "recall", Format: "typed"}
			}
		}
		return nil
	}
	canTeach := !discovery && len(lesson) > 0 && les.taught < lessonQuota(s) && len(les.pending) < maxPending
	teach := func() *Pick { return &Pick{CardID: lesson[0].c.id, Pool: "learn"} }
	if les.ready || left <= len(les.pending) {
		if p := recall(); p != nil {
			return p, nil
		}
	}
	if canTeach && les.last != "learn" && left > recallGap && (s.Shown > 0 || s.Topic != "") {
		return teach(), nil
	}
	if p := pick(reminders, "reminder"); p != nil {
		return p, nil
	}
	lastSlot := s.Shown == s.Size-1
	if lastSlot && !lightShown && len(light) > 0 && rnd.Float64() < 0.5 {
		return pick(light, "light"), nil
	}
	// A mixed round alternates reviews with new cards while it has both, so a
	// backlog never crowds out the rest. A topic round clears reviews first.
	if s.Topic != "" || len(fresh) == 0 || pools["due"] <= pools["new"] {
		if p := pick(due, "due"); p != nil {
			return p, nil
		}
	}
	if p := pickFresh(fresh, lastSubject, rnd); p != nil {
		return p, nil
	}
	if discovery || !lightShown {
		if p := pick(light, "light"); p != nil {
			return p, nil
		}
	}
	// Nothing else to put between lessons: teach another, or ask sooner.
	if canTeach && left >= len(les.pending)+2 {
		return teach(), nil
	}
	if p := recall(); p != nil {
		return p, nil
	}
	if len(practice) > 0 {
		byScore(practice)
		return pick(practice, "practice"), nil
	}
	// Nothing left to check: fill out a round that has started with ungraded
	// early practice. A round with nothing real in it still says so instead.
	if extra || s.Shown > 0 {
		return pick(early, "early"), nil
	}
	return nil, nil
}

// under reports whether the card is linked to the topic or anything below it.
// Self-assessment is not an FSRS review. Only the latest surviving
// self-grade can request another showing. Without a request, rest for today.
func selfReminders(x ledger.Execer, day time.Time) (map[string]int64, error) {
	rows, err := x.Query(`WITH grades AS (
 SELECT card_id,ts,json_extract(data,'$.remind_at') AS reminder,
 row_number() OVER(PARTITION BY card_id ORDER BY id DESC) AS position
 FROM event WHERE verb='answered' AND session_id IS NOT NULL
 AND json_extract(data,'$.evidence.kind')='self_report' AND `+ledger.Live+`)
 SELECT card_id,coalesce(reminder,?) FROM grades WHERE position=1 AND (reminder IS NOT NULL OR ts>=?)`, day.AddDate(0, 0, 1).UnixMilli(), day.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]int64{}
	for rows.Next() {
		var card string
		var at int64
		if err := rows.Scan(&card, &at); err != nil {
			return nil, err
		}
		result[card] = at
	}
	return result, rows.Err()
}

func (c *cand) under(topic string) bool {
	for _, r := range c.concepts {
		if r.ID == topic || strings.HasPrefix(r.ID, topic+".") {
			return true
		}
	}
	return false
}

func subjectOf(c *cand) string {
	if len(c.concepts) == 0 {
		return ""
	}
	return catalog.Subject(c.concepts[0].ID)
}

// prereqsMet is the outer-fringe rule: a new card is offered only when
// every prerequisite of its concepts is estimated above zero logits (about
// 50%), or was asserted known.
func prereqsMet(c *cand, prereqs map[string][]string, skill *elo.Snapshot) bool {
	for _, cc := range c.concepts {
		for _, p := range prereqs[cc.ID] {
			if a, _ := skill.Ability(p); a < 0.5 {
				return false
			}
		}
	}
	return true
}

func loadPrereqs(x ledger.Execer) (map[string][]string, error) {
	out := map[string][]string{}
	rows, err := x.Query(`SELECT src, dst FROM concept_edge WHERE type='prereq'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s, d string
		rows.Scan(&s, &d)
		out[d] = append(out[d], s)
	}
	return out, rows.Err()
}

func loadCandidates(x ledger.Execer, now time.Time) (map[string]*cand, error) {
	out := map[string]*cand{}
	rows, err := x.Query(`SELECT c.id, n.kind_id,c.template, c.schedule, coalesce(c.difficulty_prior,0),
		m.due, m.state, m.stability, m.last_review, cc.concept_id, cc.weight
		FROM card c
		JOIN note n ON n.id=c.note_id AND n.status='active'
		LEFT JOIN d_card_memory m ON m.card_id=c.id
		LEFT JOIN card_concept cc ON cc.card_id=c.id
		WHERE c.status='active' AND c.schedule <> 'never'
		ORDER BY c.id, cc.weight DESC, cc.concept_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind, template, sched string
		var prior float64
		var due, state, last *int64
		var stab *float64
		var concept *string
		var weight *float64
		if err := rows.Scan(&id, &kind, &template, &sched, &prior, &due, &state, &stab, &last, &concept, &weight); err != nil {
			return nil, err
		}
		c, ok := out[id]
		if !ok {
			c = &cand{id: id, kind: kind, template: template, schedule: sched, prior: prior, retr: -1}
			if state != nil {
				c.hasMem = true
				c.done = *state == fsrs.StateDone
				if due != nil {
					c.due = *due
				}
				if last != nil {
					c.last = *last
				}
				if stab != nil && last != nil && *stab > 0 {
					days := float64(now.UnixMilli()-*last) / 86400000
					c.retr = math.Pow(1+days/(9*(*stab)), -1)
				}
			}
			out[id] = c
		}
		if concept != nil {
			w := 1.0
			if weight != nil {
				w = *weight
			}
			c.concepts = append(c.concepts, catalog.ConceptRef{ID: *concept, Weight: w})
		}
	}
	return out, rows.Err()
}
