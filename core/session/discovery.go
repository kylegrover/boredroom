package session

import (
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/plugins/fsrs"
)

// Discovery groups one-time cards by topic, including its skill subtopics.
// Completion is not accuracy. Revealing retires a probe from this set without
// turning it into a scored miss, an FSRS review or a fresh check tomorrow.
type Discovery struct {
	ID, Title             string
	Total, Done, Revealed int
}

func Discoveries(x ledger.Execer) ([]Discovery, error) {
	sets, _, err := discoveryState(x)
	return sets, err
}

func discoveryState(x ledger.Execer) ([]Discovery, map[string]bool, error) {
	rows, err := x.Query(`SELECT DISTINCT t.id,t.title,c.id,coalesce(m.state=?,0),
 EXISTS(SELECT 1 FROM event WHERE card_id=c.id AND verb='revealed' AND `+ledger.Live+`)
 FROM concept t JOIN card_concept cc ON cc.concept_id=t.id OR instr(cc.concept_id,t.id||'.')=1
 JOIN card c ON c.id=cc.card_id AND c.status='active' AND c.schedule='once'
 JOIN note n ON n.id=c.note_id AND n.status='active'
 LEFT JOIN d_card_memory m ON m.card_id=c.id
 WHERE t.kind='discovery' AND t.status='active'
 ORDER BY t.title,t.id`, fsrs.StateDone)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var sets []Discovery
	complete := map[string]bool{}
	for rows.Next() {
		var id, title, card string
		var done, revealed bool
		if err := rows.Scan(&id, &title, &card, &done, &revealed); err != nil {
			return nil, nil, err
		}
		if len(sets) == 0 || sets[len(sets)-1].ID != id {
			sets = append(sets, Discovery{ID: id, Title: title})
		}
		d := &sets[len(sets)-1]
		d.Total++
		if done || revealed {
			complete[card] = true
			d.Done++
		}
		if revealed {
			d.Revealed++
		}
	}
	return sets, complete, rows.Err()
}
