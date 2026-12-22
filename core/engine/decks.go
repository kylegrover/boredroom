package engine

import (
	"slices"
	"strings"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/session"
	"github.com/kylegrover/boredroom/plugins/interest"
)

// A deck is one direction of an existing template, not a second catalog.
type Deck struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Count int    `json:"count"`
}

// GameItem freezes the display and match keys for the lifetime of a game.
// It stays server-side. A pack edit or retirement can't regrade a turn.
type GameItem struct {
	Card     string               `json:"card"`
	Note     string               `json:"note"`
	Concepts []catalog.ConceptRef `json:"concepts"`
	Title    string               `json:"title"`
	Prompt   exercise.Content     `json:"prompt"`
	Answers  []string             `json:"answers"`
}

type deckCard struct {
	id       string
	met      bool
	prior    float64
	concepts []catalog.ConceptRef
}

func (e *Engine) decks(x ledger.Execer) (map[string]Deck, map[string][]*deckCard, error) {
	intr, err := interest.Load(x)
	if err != nil {
		return nil, nil, err
	}
	met, err := session.Met(x)
	if err != nil {
		return nil, nil, err
	}
	rows, err := x.Query(`SELECT n.kind_id,c.template,c.id,cc.concept_id,cc.weight,coalesce(c.difficulty_prior,0)
 FROM card c JOIN note n ON n.id=c.note_id JOIN card_concept cc ON cc.card_id=c.id
 WHERE c.status='active' AND n.status='active' AND c.schedule='srs' AND c.exercise IN ('typed','reveal')
 ORDER BY c.id,cc.concept_id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	groups := map[string][]*deckCard{}
	for rows.Next() {
		var kind, name, id string
		var r catalog.ConceptRef
		var prior float64
		if err := rows.Scan(&kind, &name, &id, &r.ID, &r.Weight, &prior); err != nil {
			return nil, nil, err
		}
		key := kind + "#" + name
		g := groups[key]
		if len(g) == 0 || g[len(g)-1].id != id {
			g = append(g, &deckCard{id: id, met: met[id], prior: prior})
			groups[key] = g
		}
		c := g[len(g)-1]
		c.concepts = append(c.concepts, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	decks := map[string]Deck{}
	for key, g := range groups {
		kind, name, _ := strings.Cut(key, "#")
		k, err := e.Cat.Kind(x, kind)
		if err != nil {
			return nil, nil, err
		}
		title := k.Templates[name].GameDeck
		if title == "" {
			continue
		}
		eligible := slices.DeleteFunc(g, func(c *deckCard) bool { return intr.Flagged(c.id) || intr.CardWeight(c.concepts) <= 0 })
		if len(eligible) > 0 {
			decks[key] = Deck{key, title, len(eligible)}
			groups[key] = eligible
		}
	}
	return decks, groups, nil
}

func (e *Engine) GameDecks() (map[string]Deck, error) {
	d, _, err := e.decks(e.DB)
	return d, err
}

// LearnNext suggests the deck to learn from next: one with cards not met yet
// under session.learn_first (and under topic, if given), in the order topics
// are listed there, easiest direction first. Count is how many are waiting.
// Nil means there is nothing to teach.
func (e *Engine) LearnNext(topic string) (*Deck, error) {
	first := config.Strings(e.DB, "session.learn_first")
	if len(first) == 0 {
		return nil, nil
	}
	decks, groups, err := e.decks(e.DB)
	if err != nil {
		return nil, err
	}
	var best *Deck
	var bestPrior float64
	bestRank := len(first)
	for key, d := range decks {
		var waiting int
		var prior float64
		rank := len(first)
		for _, c := range groups[key] {
			under := func(t string) bool {
				return slices.ContainsFunc(c.concepts, func(r catalog.ConceptRef) bool { return r.ID == t || strings.HasPrefix(r.ID, t+".") })
			}
			at := slices.IndexFunc(first, under)
			if !c.met && at >= 0 && (topic == "" || under(topic)) {
				waiting++
				rank = min(rank, at)
				prior += c.prior
			}
		}
		if waiting == 0 {
			continue
		}
		prior /= float64(waiting)
		if best == nil || rank < bestRank || rank == bestRank && (prior < bestPrior || prior == bestPrior && key < best.ID) {
			best, bestPrior, bestRank = &Deck{key, d.Title, waiting}, prior, rank
		}
	}
	return best, nil
}

func (e *Engine) drawGame(x ledger.Execer, key, mode string) (Deck, []GameItem, error) {
	decks, groups, err := e.decks(x)
	if err != nil {
		return Deck{}, nil, err
	}
	d, ok := decks[key]
	if !ok {
		return Deck{}, nil, ErrGameAction
	}
	cards := groups[key]
	e.Rand.Shuffle(len(cards), func(i, j int) { cards[i], cards[j] = cards[j], cards[i] })
	limit := 20
	if mode == "pairs" {
		limit = pairLimit
	}
	if mode == "batch" {
		limit = 5
		slices.SortStableFunc(cards, func(a, b *deckCard) int {
			if a.met == b.met {
				return 0
			}
			if a.met {
				return 1
			}
			return -1
		})
	}
	var items, seeds []GameItem
	for _, c := range cards {
		l, err := exercise.Load(x, e.Cat, c.id)
		if err != nil {
			return Deck{}, nil, err
		}
		v, err := exercise.Render(x, e.Cat, l, &exercise.Presented{Exercise: l.T.Exercise})
		if err != nil {
			return Deck{}, nil, err
		}
		answers := catalog.Alternatives(catalog.Expand(l.T.GameAliases+" | "+l.T.Answer, l.Note.Fields))
		if len(answers) == 0 || v.Title == "" && v.Prompt.Text == "" && v.Prompt.Image == "" {
			continue
		}
		item := GameItem{c.id, l.Note.ID, l.Card.Concepts, v.Title, v.Prompt, answers}
		if mode == "pairs" {
			// Find a compatible starting pair before committing to any card.
			// A broad first answer might conflict with every other prompt.
			if len(items) == 0 {
				i := slices.IndexFunc(seeds, func(a GameItem) bool { return compatiblePair(a, item) })
				if i < 0 {
					seeds = append(seeds, item)
					continue
				}
				items = append(items, seeds[i])
			} else if slices.ContainsFunc(items, func(a GameItem) bool { return !compatiblePair(a, item) }) {
				continue
			}
		}
		items = append(items, item)
		if len(items) == limit {
			break
		}
	}
	if len(items) == 0 {
		if mode == "pairs" {
			return Deck{}, nil, ErrNoPairs
		}
		return Deck{}, nil, ErrGameAction
	}
	return d, items, nil
}
