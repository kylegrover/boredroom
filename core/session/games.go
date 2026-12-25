package session

import (
	"time"

	"github.com/kylegrover/boredroom/core/ledger"
)

// GameCooldown is a guard against checking a just-disclosed answer, not a
// change to memory. One small preference for a later check expires in a week.
const GameCooldown = 2 * time.Hour

// gameMisses maps each card to its latest game miss in the past week. A
// miss only makes a learned card come back for a real graded check sooner
// (see Next); it never writes to memory, because in-game answers are massed
// and seen moments earlier. Exposure cools down the entire note, but a
// retrieval miss only tells us about the direction actually attempted.
func gameMisses(x ledger.Execer, now time.Time) (map[string]int64, error) {
	rows, err := x.Query(`SELECT card_id,max(ts) FROM event
 WHERE verb=? AND ts>=? AND card_id IS NOT NULL AND json_extract(data,'$.hit')=0
 AND json_extract(data,'$.phase') IN ('recall','unlimited')
 GROUP BY card_id`, ledger.GameTurn, now.AddDate(0, 0, -7).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// Met lists the cards whose note has been taught or tried: copied in Learn a
// batch, answered, revealed or marked as known, in any direction and at any
// time.
func Met(x ledger.Execer) (map[string]bool, error) {
	rows, err := x.Query(`SELECT DISTINCT c.id FROM event e JOIN card c ON e.note_id=c.note_id
 WHERE e.verb IN (?,?,?) OR (e.verb=? AND json_extract(e.data,'$.display')='copy')`,
		ledger.Answered, ledger.Revealed, ledger.Asserted, ledger.GameShown)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// gamePractice maps each card to when its note was last practised, in a game
// or in a round's own lesson, within the past week.
func gamePractice(x ledger.Execer, now time.Time) (map[string]int64, error) {
	rows, err := x.Query(`SELECT c.id,max(e.ts) FROM event e JOIN card c ON e.note_id=c.note_id
 WHERE (e.verb IN (?,?) OR e.verb IN (?,?,?) AND json_extract(e.data,'$.evidence.purpose') IN ('learn','recall'))
 AND e.ts>=? GROUP BY c.id`, ledger.GameShown, ledger.GameTurn, ledger.Answered, ledger.Revealed, ledger.Asserted, now.AddDate(0, 0, -7).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	played := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		played[id] = at
	}
	return played, rows.Err()
}
