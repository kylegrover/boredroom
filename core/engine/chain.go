package engine

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// Border chain: get from one country to another by naming a neighbour at a
// time. It uses the place index of any installed pack that lists borders.
const (
	ChainStarted = "x.chain.started"
	ChainTurn    = "x.chain.turn"
	chainMisses  = 5
)

var ErrNoChain = errors.New("no border chain available")

// Chain pins the pack revision, so later map edits can't regrade a run.
type Chain struct {
	ID       string        `json:"-"`
	Rules    string        `json:"rules"`
	Pack     string        `json:"pack"`
	Revision string        `json:"revision"`
	From     string        `json:"from"`
	To       string        `json:"to"`
	Shortest int           `json:"shortest"` // fewest countries in between
	Progress ChainProgress `json:"-"`
}

// Each turn stores the move and the resulting state, like the other games.
type ChainProgress struct {
	Turn   string      `json:"-"`
	Action string      `json:"action,omitempty"`
	Guess  string      `json:"guess,omitempty"`
	Hit    bool        `json:"hit,omitempty"`
	Path   []string    `json:"path"` // starts at From; ends at To once solved
	Misses []ChainMiss `json:"misses,omitempty"`
	Hints  int         `json:"hints,omitempty"`
	End    string      `json:"end,omitempty"`
}

type ChainMiss struct {
	At    string `json:"at"`
	Guess string `json:"guess"`
}

func (c *Chain) Current() string { return c.Progress.Path[len(c.Progress.Path)-1] }
func (c *Chain) Remaining() int  { return chainMisses - len(c.Progress.Misses) }
func (c *Chain) Solved() bool    { return c.Progress.End == "Connected" }

// Between counts the countries named so far, without the two ends.
func (c *Chain) Between() int {
	n := len(c.Progress.Path) - 1
	if c.Solved() {
		n--
	}
	return n
}

// steps gives the number of borders to cross from one place to each other.
func (idx *placeIndex) steps(from string) map[string]int {
	dist := map[string]int{from: 0}
	for queue := []string{from}; len(queue) > 0; queue = queue[1:] {
		for _, next := range idx.lands[queue[0]].Borders {
			if _, seen := dist[next]; !seen {
				dist[next] = dist[queue[0]] + 1
				queue = append(queue, next)
			}
		}
	}
	return dist
}

// route is a shortest route including both ends, or nil without one.
func (idx *placeIndex) route(from, to string) []string {
	dist := idx.steps(to)
	if _, ok := dist[from]; !ok {
		return nil
	}
	out := []string{from}
	for at := from; at != to; {
		for _, next := range idx.lands[at].Borders {
			if dist[next] == dist[at]-1 {
				at = next
				break
			}
		}
		out = append(out, at)
	}
	return out
}

// lastPlaces keeps the latest parsed index: page loads ask for it each time,
// and a revision is a content hash, so an entry can't go stale. Read only.
var lastPlaces atomic.Pointer[cachedPlaces]

type cachedPlaces struct {
	pack, revision string
	idx            *placeIndex
}

func loadPlaces(x ledger.Execer, pack, revision string) (*placeIndex, error) {
	if c := lastPlaces.Load(); c != nil && c.pack == pack && c.revision == revision {
		return c.idx, nil
	}
	b, err := packAsset(x, pack, revision, outlinePlaces)
	if err != nil {
		return nil, err
	}
	idx, err := parsePlaces(b)
	if err != nil {
		return nil, err
	}
	idx.pairs = sync.OnceValue(idx.chainPairs)
	lastPlaces.Store(&cachedPlaces{pack, revision, idx})
	return idx, nil
}

// chainSource finds an installed pack whose place index lists borders.
func chainSource(x ledger.Execer) (pack, revision string, idx *placeIndex, err error) {
	rows, err := x.Query(`SELECT s.id,s.cursor FROM source s JOIN pack_asset a ON 'pack:'||a.pack=s.id AND a.revision=s.cursor
 WHERE a.path=? AND EXISTS(SELECT 1 FROM note WHERE source_id=s.id AND status='active') ORDER BY s.id`, outlinePlaces)
	if err != nil {
		return "", "", nil, err
	}
	var found [][2]string
	for rows.Next() {
		var id, rev string
		if err := rows.Scan(&id, &rev); err != nil {
			rows.Close()
			return "", "", nil, err
		}
		found = append(found, [2]string{strings.TrimPrefix(id, "pack:"), rev})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return "", "", nil, err
	}
	for _, f := range found {
		idx, err := loadPlaces(x, f[0], f[1])
		if err != nil {
			return "", "", nil, err
		}
		if len(idx.lands) > 0 {
			return f[0], f[1], idx, nil
		}
	}
	return "", "", nil, ErrNoChain
}

// chainPairs lists the pairs worth playing by how many countries lie in
// between: two to four, or one when the map offers nothing longer.
func (idx *placeIndex) chainPairs() map[int][][2]string {
	out := map[int][][2]string{}
	for _, from := range idx.names {
		if _, ok := idx.lands[from]; !ok {
			continue
		}
		for to, n := range idx.steps(from) {
			if n >= 2 && n <= 5 {
				out[n-1] = append(out[n-1], [2]string{from, to})
			}
		}
	}
	if len(out) > 1 {
		delete(out, 1)
	}
	for _, pairs := range out {
		slices.SortFunc(pairs, func(a, b [2]string) int {
			return strings.Compare(a[0]+"\x00"+a[1], b[0]+"\x00"+b[1])
		})
	}
	return out
}

// ChainReady reports whether a chain can be started, and the latest run if
// it's unfinished. It never writes.
func (e *Engine) ChainReady() (bool, *Chain, error) {
	_, _, idx, err := chainSource(e.DB)
	if errors.Is(err, ErrNoChain) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	if len(idx.pairs()) == 0 {
		return false, nil, nil
	}
	last, err := ledger.List(e.DB, ledger.Filter{Verb: ChainStarted, Desc: true, Limit: 1})
	if err != nil || len(last) == 0 {
		return true, nil, err
	}
	c, err := e.Chain(last[0].ID)
	if err != nil || c.Progress.End != "" {
		return true, nil, err
	}
	return true, c, nil
}

func (e *Engine) StartChain() (string, error) {
	id := ledger.NewID()
	err := e.Runner.Write(func(tx *model.Tx) error {
		pack, rev, idx, err := chainSource(tx)
		if err != nil {
			return err
		}
		pairs := idx.pairs()
		if len(pairs) == 0 {
			return ErrNoChain
		}
		// Draw the length first: long chains have far more pairs.
		var lengths []int
		for n := range pairs {
			lengths = append(lengths, n)
		}
		slices.Sort(lengths)
		n := lengths[e.Rand.IntN(len(lengths))]
		p := pairs[n][e.Rand.IntN(len(pairs[n]))]
		ev := &ledger.Event{ID: id, Actor: "me", Verb: ChainStarted, SessionID: id, TS: e.Now().UnixMilli()}
		ev.SetData(Chain{Rules: "chain/v1", Pack: pack, Revision: rev, From: p[0], To: p[1], Shortest: n})
		return tx.Emit(ev)
	})
	return id, err
}

func loadChain(x ledger.Execer, id string) (*Chain, error) {
	ev, err := ledger.Get(x, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoChain
	}
	if err != nil {
		return nil, err
	}
	if ev.Verb != ChainStarted {
		return nil, ErrNoChain
	}
	var c Chain
	if err := ev.DataInto(&c); err != nil {
		return nil, err
	}
	if c.Rules != "chain/v1" {
		return nil, errors.New("unknown border chain rules")
	}
	c.ID = id
	c.Progress = ChainProgress{Turn: id, Path: []string{c.From}}
	turns, err := ledger.List(x, ledger.Filter{SessionID: id, Verb: ChainTurn, Desc: true, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(turns) > 0 {
		c.Progress = ChainProgress{}
		if err := turns[0].DataInto(&c.Progress); err != nil {
			return nil, err
		}
		if len(c.Progress.Path) == 0 {
			return nil, errors.New("border chain turn has no path")
		}
		c.Progress.Turn = turns[0].ID
	}
	return &c, nil
}

func (e *Engine) Chain(id string) (*Chain, error) { return loadChain(e.DB, id) }

// ChainView is what a page needs besides the run itself.
type ChainView struct {
	Names []string // every country with a land border, the same for each run
	Lands map[string]Land
	Route []string // a shortest route; only once the run is over
}

func (e *Engine) ChainView(c *Chain) (*ChainView, error) {
	idx, err := loadPlaces(e.DB, c.Pack, c.Revision)
	if err != nil {
		return nil, err
	}
	v := &ChainView{Lands: idx.lands}
	for _, name := range idx.names {
		if _, ok := idx.lands[name]; ok {
			v.Names = append(v.Names, name)
		}
	}
	if c.Progress.End != "" {
		v.Route = idx.route(c.From, c.To)
	}
	return v, nil
}

// PlayChain is the only write path for a run. Unknown and repeated names
// return an error and cost nothing.
func (e *Engine) PlayChain(id, turn, action, guess string) error {
	return e.Runner.Write(func(tx *model.Tx) error {
		c, err := loadChain(tx, id)
		if err != nil {
			return err
		}
		p := &c.Progress
		if p.Turn != turn || p.End != "" {
			return ErrGameTurn
		}
		idx, err := loadPlaces(tx, c.Pack, c.Revision)
		if err != nil {
			return err
		}
		at := c.Current()
		p.Action, p.Guess, p.Hit = action, "", false
		step := func(name string) {
			p.Guess, p.Hit = name, true
			// A hint may lead back the way you came.
			if i := slices.Index(p.Path, name); i >= 0 {
				p.Path = p.Path[:i+1]
				return
			}
			p.Path = append(p.Path, name)
			if name != c.To && slices.Contains(idx.lands[name].Borders, c.To) {
				p.Path = append(p.Path, c.To)
			}
			if c.Current() == c.To {
				p.End = "Connected"
			}
		}
		switch action {
		case "guess":
			name := idx.resolve(guess).Name
			if _, ok := idx.lands[name]; !ok {
				return ErrUnknownPlace
			}
			if slices.Contains(p.Path, name) || slices.Contains(p.Misses, ChainMiss{at, name}) {
				return ErrRepeatedGuess
			}
			if slices.Contains(idx.lands[at].Borders, name) {
				step(name)
				break
			}
			p.Guess = name
			p.Misses = append(p.Misses, ChainMiss{at, name})
			if c.Remaining() <= 0 {
				p.End = "Out of tries"
			}
		case "hint":
			p.Hints++
			step(idx.route(at, c.To)[1])
		case "back":
			if len(p.Path) < 2 {
				return ErrGameAction
			}
			p.Path = p.Path[:len(p.Path)-1]
		case "reveal":
			p.End = "Route shown"
		default:
			return ErrGameAction
		}
		ev := &ledger.Event{Actor: "me", Verb: ChainTurn, SessionID: id, RefID: turn, TS: e.Now().UnixMilli()}
		ev.SetData(p)
		return tx.Emit(ev)
	})
}
