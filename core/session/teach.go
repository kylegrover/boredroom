package session

import (
	"github.com/kylegrover/boredroom/core/ledger"
)

// Teaching inside a round: a new item is shown with its answer (pool
// "learn"), then asked a few cards later (pool "recall"). Neither counts as
// a check, because the answer was just on screen. A later round checks it.
const (
	recallGap  = 3 // cards from meeting an item to being asked for it
	maxPending = 2 // items met but not yet asked for, at one time
)

type lessons struct {
	taught  int      // items met this round
	last    string   // pool of the latest card
	pending []string // still to be asked for, oldest first
	ready   bool     // the first pending one has waited long enough
}

// loadLessons reads this round's lessons from the ledger. A skipped lesson
// is not asked for; a missed recall comes back once.
func loadLessons(x ledger.Execer, sid string) (*lessons, error) {
	type result struct {
		verb    string
		correct bool
	}
	results := map[string]result{}
	rows, err := x.Query(`SELECT ref_id, verb, coalesce(correct,0) FROM event
		WHERE session_id=? AND verb IN (?,?) AND ref_id IS NOT NULL`, sid, ledger.Answered, ledger.Revealed)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var ref string
		var r result
		if err := rows.Scan(&ref, &r.verb, &r.correct); err != nil {
			rows.Close()
			return nil, err
		}
		results[ref] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = x.Query(`SELECT id, card_id, coalesce(json_extract(data,'$.pool'),'') FROM event
		WHERE session_id=? AND verb=? ORDER BY id`, sid, ledger.Presented)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	l := &lessons{}
	since := map[string]int{}
	asked := map[string]int{}
	n := 0
	drop := func(card string) {
		for i, id := range l.pending {
			if id == card {
				l.pending = append(l.pending[:i], l.pending[i+1:]...)
				return
			}
		}
	}
	for ; rows.Next(); n++ {
		var id, card, pool string
		if err := rows.Scan(&id, &card, &pool); err != nil {
			return nil, err
		}
		l.last = pool
		r, done := results[id]
		switch pool {
		case "learn":
			l.taught++
			if done {
				l.pending = append(l.pending, card)
				since[card] = n
			}
		case "recall":
			asked[card]++
			drop(card)
			if done && !r.correct && asked[card] < 2 {
				l.pending = append(l.pending, card)
				since[card] = n
			}
		}
	}
	l.ready = len(l.pending) > 0 && n-since[l.pending[0]] >= recallGap
	return l, rows.Err()
}

// lessonQuota is how many items a round may introduce.
func lessonQuota(s *State) int {
	if s.Topic != "" {
		return max(1, s.Size/3)
	}
	return max(1, s.Size/6)
}
