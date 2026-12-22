package catalog

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/kylegrover/boredroom/core/ledger"
)

// Concept is something you can know.
type Concept struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Kind        string            `json:"kind,omitempty"`
	ParentID    string            `json:"parent_id,omitempty"`
	ExternalIDs map[string]string `json:"external_ids,omitempty"`
	Owner       string            `json:"owner,omitempty"`
	Status      string            `json:"status,omitempty"`
}

// Edge links two concepts.
type Edge struct {
	Src    string  `json:"src"`
	Dst    string  `json:"dst"`
	Type   string  `json:"type"` // prereq | encompasses | related
	Weight float64 `json:"weight,omitempty"`
}

// NoteIn is a note as a pack, plugin or API client proposes it.
type NoteIn struct {
	ID         string         `json:"id,omitempty"`  // full id; else built from source and key
	Key        string         `json:"key,omitempty"` // stable key; else read from the kind's key field
	Kind       string         `json:"kind"`
	Fields     map[string]any `json:"fields"`
	Difficulty *float64       `json:"difficulty,omitempty"` // logit prior for its cards
}

// NoteBatch is an idempotent upsert keyed by stable ids.
type NoteBatch struct {
	Kinds    []KindSpec `json:"kinds,omitempty"`
	Concepts []Concept  `json:"concepts,omitempty"`
	Edges    []Edge     `json:"edges,omitempty"`
	Notes    []NoteIn   `json:"notes,omitempty"`
	Retire   []string   `json:"retire,omitempty"` // note ids no longer offered
}

// Note is a stored note.
type Note struct {
	ID           string         `json:"id"`
	KindID       string         `json:"kind"`
	SourceID     string         `json:"source"`
	PackRevision string         `json:"pack_revision,omitempty"`
	Fields       map[string]any `json:"fields"`
	Difficulty   float64        `json:"difficulty"`
	Status       string         `json:"status"`
}

// Card is a stored card with its concept links.
type Card struct {
	ID              string       `json:"id"`
	NoteID          string       `json:"note_id"`
	Template        string       `json:"template"`
	Exercise        string       `json:"exercise"`
	Schedule        string       `json:"schedule"`
	DifficultyPrior float64      `json:"difficulty_prior"`
	Status          string       `json:"status"`
	Concepts        []ConceptRef `json:"concepts"`
}

// Stats counts what a batch changed.
type Stats struct {
	Kinds, Concepts, Edges, Added, Updated, Unchanged, Retired, Cards int
}

func (s Stats) String() string {
	return fmt.Sprintf("%d notes added, %d updated, %d unchanged, %d retired; %d cards",
		s.Added, s.Updated, s.Unchanged, s.Retired, s.Cards)
}

// Catalog reads and writes the catalog tables, with small caches for kinds
// and per-kind note lists. Every method takes the Execer to use, because the
// database has one connection and a caller may be inside a transaction.
type Catalog struct {
	mu     sync.RWMutex
	kinds  map[string]*KindSpec
	byKind map[string][]*Note
}

// New returns an empty catalog.
func New() *Catalog {
	return &Catalog{kinds: map[string]*KindSpec{}, byKind: map[string][]*Note{}}
}

// Invalidate drops the caches; call it after committing a catalog write.
func (c *Catalog) Invalidate() {
	c.mu.Lock()
	c.kinds = map[string]*KindSpec{}
	c.byKind = map[string][]*Note{}
	c.mu.Unlock()
}

// EnsureSource creates or updates a source row.
func (c *Catalog) EnsureSource(x ledger.Execer, id, typ, version, origin string, at int64) error {
	_, err := x.Exec(`INSERT INTO source(id, type, version, origin, installed_at) VALUES (?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET type=excluded.type, version=excluded.version, origin=excluded.origin`,
		id, typ, version, origin, at)
	return err
}

// Apply validates and upserts a batch for one source. Notes are keyed by
// stable ids, so re-applying the same batch changes nothing and editing a
// note keeps its cards' history. If prune is set, the source's notes missing
// from the batch are retired (a full pack sync).
func (c *Catalog) Apply(x ledger.Execer, sourceID string, b NoteBatch, prune bool, now int64) (Stats, error) {
	var st Stats
	defer c.Invalidate()
	owner := sourceID
	kinds := map[string]*KindSpec{}
	for i := range b.Kinds {
		k := b.Kinds[i]
		k.normalize() // not Validate: this also replays old batches
		if !strings.HasPrefix(k.ID, sourceKey(sourceID)+"/") {
			return st, fmt.Errorf("source %s may only define kinds named %s/...", sourceID, sourceKey(sourceID))
		}
		spec, _ := json.Marshal(k)
		res, err := x.Exec(`INSERT INTO kind(id, version, source_id, spec) VALUES (?,?,?,?)
   ON CONFLICT(id) DO UPDATE SET version=excluded.version, spec=excluded.spec WHERE kind.source_id=excluded.source_id`, k.ID, k.Version, sourceID, string(spec))
		if err := owned(res, err, k.ID); err != nil {
			return st, err
		}
		kinds[k.ID] = &k
		st.Kinds++
	}
	for _, cn := range b.Concepts {
		if !ValidConceptID(cn.ID) {
			return st, fmt.Errorf("invalid concept id %q", cn.ID)
		}
		if err := c.upsertConcept(x, cn, owner); err != nil {
			return st, err
		}
		st.Concepts++
	}
	for _, e := range b.Edges {
		if !ValidConceptID(e.Src) || !ValidConceptID(e.Dst) {
			return st, fmt.Errorf("invalid edge %s -> %s", e.Src, e.Dst)
		}
		if e.Type != "prereq" && e.Type != "encompasses" && e.Type != "related" {
			return st, fmt.Errorf("edge %s -> %s: unknown type %q", e.Src, e.Dst, e.Type)
		}
		if e.Weight == 0 {
			e.Weight = 1
		}
		res, err := x.Exec(`INSERT INTO concept_edge(src, dst, type, weight, owner) VALUES (?,?,?,?,?)
   ON CONFLICT(src,dst,type) DO UPDATE SET weight=excluded.weight WHERE concept_edge.owner=excluded.owner`, e.Src, e.Dst, e.Type, e.Weight, owner)
		if err := owned(res, err, e.Src+" -> "+e.Dst); err != nil {
			return st, err
		}
		st.Edges++
	}
	seen := map[string]bool{}
	for _, n := range b.Notes {
		k := kinds[n.Kind]
		if k == nil {
			var err error
			if k, err = c.Kind(x, n.Kind); err != nil {
				return st, fmt.Errorf("note of unknown kind %q", n.Kind)
			}
		}
		id, err := ResolveNoteID(sourceID, k, n)
		if err != nil {
			return st, err
		}
		if seen[id] {
			return st, fmt.Errorf("duplicate note id %s", id)
		}
		seen[id] = true
		res, nCards, err := c.upsertNote(x, sourceID, owner, k, id, n, now)
		if err != nil {
			return st, fmt.Errorf("note %s: %w", id, err)
		}
		st.Cards += nCards
		switch res {
		case "added":
			st.Added++
		case "updated":
			st.Updated++
		default:
			st.Unchanged++
		}
	}
	for _, id := range b.Retire {
		ok, err := c.RetireNote(x, id, sourceID, now)
		if err != nil {
			return st, err
		}
		if ok {
			st.Retired++
		}
	}
	if prune {
		rows, err := x.Query(`SELECT id FROM note WHERE source_id=? AND status='active'`, sourceID)
		if err != nil {
			return st, err
		}
		var gone []string
		for rows.Next() {
			var id string
			rows.Scan(&id)
			if !seen[id] {
				gone = append(gone, id)
			}
		}
		rows.Close()
		for _, id := range gone {
			if _, err := c.RetireNote(x, id, sourceID, now); err != nil {
				return st, err
			}
			st.Retired++
		}
	}
	return st, nil
}

func owned(res sql.Result, err error, id string) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s belongs to another source", id)
	}
	return nil
}

func sourceKey(sourceID string) string {
	if i := strings.IndexByte(sourceID, ':'); i >= 0 {
		return sourceID[i+1:]
	}
	return sourceID
}

// ResolveNoteID uses exactly the same key rules during review and publication.
func ResolveNoteID(source string, k *KindSpec, n NoteIn) (string, error) {
	prefix := sourceKey(source)
	if n.ID != "" {
		if !strings.HasPrefix(n.ID, prefix+":") || len(n.ID) == len(prefix)+1 || strings.ContainsAny(n.ID, "# ") {
			return "", fmt.Errorf("invalid note ID %q for %s", n.ID, prefix)
		}
		return n.ID, nil
	}
	key := n.Key
	if key == "" {
		if kf := k.KeyField(); kf != "" {
			key = FieldString(n.Fields[kf])
		}
	}
	if key == "" {
		return "", fmt.Errorf("note of kind %s has no key", k.ID)
	}
	if strings.ContainsAny(key, "# ") {
		return "", fmt.Errorf("note key %q may not contain '#' or spaces", key)
	}
	return prefix + ":" + key, nil
}

func hashFields(fields map[string]any, diff *float64) string {
	b, _ := json.Marshal(fields) // map keys marshal sorted
	h := sha256.New()
	h.Write(b)
	if diff != nil {
		fmt.Fprintf(h, "|%g", *diff)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (c *Catalog) upsertNote(x ledger.Execer, sourceID, owner string, k *KindSpec, id string, n NoteIn, now int64) (string, int, error) {
	for name, v := range n.Fields {
		f, ok := k.Fields[name]
		if !ok {
			return "", 0, fmt.Errorf("unknown field %q for kind %s", name, k.ID)
		}
		if f.Type == "list" || f.Type == "bbox" {
			if _, ok := v.([]any); !ok && v != nil {
				return "", 0, fmt.Errorf("field %q must be a list", name)
			}
		}
	}
	hash := hashFields(n.Fields, n.Difficulty)
	var oldHash, oldStatus, holder, oldKind string
	err := x.QueryRow(`SELECT hash,status,source_id,kind_id FROM note WHERE id=?`, id).Scan(&oldHash, &oldStatus, &holder, &oldKind)
	// Only existing, non-pack IDs can conflict with a reviewed publication.
	// Withdrawal must never retire a later batch's replacement.
	if err == nil && !strings.HasPrefix(sourceID, "pack:") {
		var reserved bool
		if err := x.QueryRow(`SELECT EXISTS(SELECT 1 FROM event e, json_each(e.data,'$.batch.notes') n
    WHERE e.verb='proposed' AND e.ref_id IS NOT NULL AND json_extract(e.data,'$.source')=?
    AND json_extract(n.value,'$.id')=?)`, sourceID, id).Scan(&reserved); err != nil {
			return "", 0, err
		}
		if reserved {
			return "", 0, fmt.Errorf("note %s belongs to a reviewed proposal", id)
		}
	}
	fields, _ := json.Marshal(n.Fields)
	var diff any
	if n.Difficulty != nil {
		diff = *n.Difficulty
	}
	res := "unchanged"
	switch {
	case errors.Is(err, sql.ErrNoRows):
		res = "added"
		if _, err := x.Exec(`INSERT INTO note(id, kind_id, source_id, fields, hash, difficulty, status, created_at, updated_at)
			VALUES (?,?,?,?,?,?, 'active', ?, ?)`, id, k.ID, sourceID, string(fields), hash, diff, now, now); err != nil {
			return "", 0, err
		}
	case err != nil:
		return "", 0, err
	case holder != sourceID:
		return "", 0, fmt.Errorf("belongs to %s", holder)
	case oldKind != k.ID:
		return "", 0, errors.New("changing the kind requires a new note ID")
	case oldHash != hash || oldStatus != "active":
		res = "updated"
		if _, err := x.Exec(`UPDATE note SET kind_id=?, fields=?, hash=?, difficulty=?, status='active', updated_at=? WHERE id=?`,
			k.ID, string(fields), hash, diff, now, id); err != nil {
			return "", 0, err
		}
	}
	nCards, err := c.syncCards(x, owner, k, id, n.Fields, n.Difficulty)
	return res, nCards, err
}

// syncCards makes one card per template whose required fields are present,
// and retires cards whose template went away.
func (c *Catalog) syncCards(x ledger.Execer, owner string, k *KindSpec, noteID string, fields map[string]any, diff *float64) (int, error) {
	want := map[string]bool{}
	n := 0
	for _, name := range k.TemplateNames() {
		t := k.Templates[name]
		ok := true
		for _, r := range t.Requires {
			if FieldString(fields[r]) == "" {
				ok = false
			}
		}
		if !ok {
			continue
		}
		cardID := noteID + "#" + name
		want[cardID] = true
		prior := t.Difficulty
		if diff != nil {
			prior += *diff
		}
		if _, err := x.Exec(`INSERT INTO card(id, note_id, template, exercise, schedule, difficulty_prior, status)
			VALUES (?,?,?,?,?,?, 'active')
			ON CONFLICT(id) DO UPDATE SET exercise=excluded.exercise, schedule=excluded.schedule,
			  difficulty_prior=excluded.difficulty_prior,
			  status=CASE WHEN card.status='suspended' THEN 'suspended' ELSE 'active' END`,
			cardID, noteID, name, t.Exercise, t.EffectiveSchedule(), prior); err != nil {
			return n, err
		}
		if _, err := x.Exec(`DELETE FROM card_concept WHERE card_id=?`, cardID); err != nil {
			return n, err
		}
		for _, ref := range t.Concepts {
			cid, last := ExpandConcept(ref.ID, fields)
			if !ValidConceptID(cid) {
				return n, fmt.Errorf("template %s makes invalid concept id %q", name, cid)
			}
			title := last
			if f, ok := SoleField(lastSegment(ref.ID)); ok && f == k.KeyField() {
				title = First(FieldString(fields[k.PrimaryField()]))
			}
			if err := c.ensureConcept(x, cid, title, owner); err != nil {
				return n, err
			}
			w := ref.Weight
			if w == 0 {
				w = 1
			}
			if _, err := x.Exec(`INSERT INTO card_concept(card_id, concept_id, weight) VALUES (?,?,?)
				ON CONFLICT(card_id, concept_id) DO UPDATE SET weight=excluded.weight`, cardID, cid, w); err != nil {
				return n, err
			}
		}
		n++
	}
	rows, err := x.Query(`SELECT id FROM card WHERE note_id=? AND status<>'retired'`, noteID)
	if err != nil {
		return n, err
	}
	var gone []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		if !want[id] {
			gone = append(gone, id)
		}
	}
	rows.Close()
	for _, id := range gone {
		if _, err := x.Exec(`UPDATE card SET status='retired' WHERE id=?`, id); err != nil {
			return n, err
		}
	}
	return n, nil
}

func lastSegment(pattern string) string {
	if i := strings.LastIndexByte(pattern, '.'); i >= 0 {
		return pattern[i+1:]
	}
	return pattern
}

// ensureConcept creates a concept and its missing ancestors without
// overwriting concepts that already exist.
func (c *Catalog) ensureConcept(x ledger.Execer, id, title, owner string) error {
	for cur, t := id, title; cur != ""; cur, t = ParentID(cur), "" {
		if t == "" {
			t = Humanize(lastSegment(cur))
		}
		res, err := x.Exec(`INSERT INTO concept(id, title, parent_id, owner) VALUES (?,?,?,?) ON CONFLICT(id) DO NOTHING`,
			cur, t, nullable(ParentID(cur)), owner)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil // this one and its ancestors already exist
		}
	}
	return nil
}

func (c *Catalog) upsertConcept(x ledger.Execer, cn Concept, owner string) error {
	if cn.Title == "" {
		cn.Title = Humanize(lastSegment(cn.ID))
	}
	if cn.Kind == "" {
		cn.Kind = "fact"
	}
	parent := cn.ParentID
	if parent == "" {
		parent = ParentID(cn.ID)
	}
	if parent != "" {
		if err := c.ensureConcept(x, parent, "", owner); err != nil {
			return err
		}
	}
	var ext any
	if len(cn.ExternalIDs) > 0 {
		b, _ := json.Marshal(cn.ExternalIDs)
		ext = string(b)
	}
	res, err := x.Exec(`INSERT INTO concept(id, title, kind, parent_id, external_ids, owner) VALUES (?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET title=excluded.title, kind=excluded.kind, parent_id=excluded.parent_id,
		  external_ids=coalesce(excluded.external_ids, concept.external_ids), status='active' WHERE concept.owner=excluded.owner`,
		cn.ID, cn.Title, cn.Kind, nullable(parent), ext, owner)
	return owned(res, err, cn.ID)
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// RetireSource retires active notes in one operation. Leave previously
// pruned notes' timestamps at the revision that actually retired them.
func (c *Catalog) RetireSource(x ledger.Execer, sourceID string, at int64) (int, error) {
	res, err := x.Exec(`UPDATE note SET status='retired', updated_at=? WHERE source_id=? AND status='active'`, at, sourceID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return 0, err
	}
	_, err = x.Exec(`UPDATE card SET status='retired' WHERE note_id IN (SELECT id FROM note WHERE source_id=?)`, sourceID)
	c.Invalidate()
	return int(n), err
}

// RetireNote marks a note and its cards retired. History stays. When
// sourceID is set, only that source's notes may be retired.
func (c *Catalog) RetireNote(x ledger.Execer, id, sourceID string, at int64) (bool, error) {
	q, args := `UPDATE note SET status='retired', updated_at=? WHERE id=? AND status<>'retired'`, []any{at, id}
	if sourceID != "" {
		var foreign bool
		if err := x.QueryRow(`SELECT EXISTS(SELECT 1 FROM note WHERE id=? AND source_id<>?)`, id, sourceID).Scan(&foreign); err != nil {
			return false, err
		}
		if foreign {
			return false, fmt.Errorf("note %s belongs to another source", id)
		}
		q += ` AND source_id=?`
		args = append(args, sourceID)
	}
	res, err := x.Exec(q, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	_, err = x.Exec(`UPDATE card SET status='retired' WHERE note_id=?`, id)
	c.Invalidate()
	return true, err
}

// Kind loads a kind spec (cached).
func (c *Catalog) Kind(x ledger.Execer, id string) (*KindSpec, error) {
	c.mu.RLock()
	k := c.kinds[id]
	c.mu.RUnlock()
	if k != nil {
		return k, nil
	}
	var spec string
	if err := x.QueryRow(`SELECT spec FROM kind WHERE id=?`, id).Scan(&spec); err != nil {
		return nil, err
	}
	k = &KindSpec{}
	if err := json.Unmarshal([]byte(spec), k); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.kinds[id] = k
	c.mu.Unlock()
	return k, nil
}

// Note loads one note.
func (c *Catalog) Note(x ledger.Execer, id string) (*Note, error) {
	return scanNote(x.QueryRow(`SELECT id, kind_id, source_id, fields, coalesce(difficulty,0), status, pack_revision FROM note WHERE id=?`, id))
}

func scanNote(r interface{ Scan(...any) error }) (*Note, error) {
	var n Note
	var fields string
	if err := r.Scan(&n.ID, &n.KindID, &n.SourceID, &fields, &n.Difficulty, &n.Status, &n.PackRevision); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(fields), &n.Fields); err != nil {
		return nil, err
	}
	return &n, nil
}

// NotesOfKind returns the active notes of a kind (cached), for distractors
// and map shapes.
func (c *Catalog) NotesOfKind(x ledger.Execer, kindID string) ([]*Note, error) {
	c.mu.RLock()
	ns, ok := c.byKind[kindID]
	c.mu.RUnlock()
	if ok {
		return ns, nil
	}
	rows, err := x.Query(`SELECT id, kind_id, source_id, fields, coalesce(difficulty,0), status, pack_revision FROM note
		WHERE kind_id=? AND status='active' ORDER BY id`, kindID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		ns = append(ns, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.byKind[kindID] = ns
	c.mu.Unlock()
	return ns, nil
}

// Card loads a card and its concept links.
func (c *Catalog) Card(x ledger.Execer, id string) (*Card, error) {
	var cd Card
	if err := x.QueryRow(`SELECT id, note_id, template, exercise, schedule, coalesce(difficulty_prior,0), status
		FROM card WHERE id=?`, id).Scan(&cd.ID, &cd.NoteID, &cd.Template, &cd.Exercise, &cd.Schedule,
		&cd.DifficultyPrior, &cd.Status); err != nil {
		return nil, err
	}
	rows, err := x.Query(`SELECT concept_id, weight FROM card_concept WHERE card_id=? ORDER BY weight DESC, concept_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r ConceptRef
		rows.Scan(&r.ID, &r.Weight)
		cd.Concepts = append(cd.Concepts, r)
	}
	return &cd, rows.Err()
}

// Concept loads one concept.
func (c *Catalog) Concept(x ledger.Execer, id string) (*Concept, error) {
	var cn Concept
	var parent, ext sql.NullString
	err := x.QueryRow(`SELECT id, title, kind, parent_id, external_ids, owner, status FROM concept WHERE id=?`, id).
		Scan(&cn.ID, &cn.Title, &cn.Kind, &parent, &ext, &cn.Owner, &cn.Status)
	if err != nil {
		return nil, err
	}
	cn.ParentID = parent.String
	if ext.Valid {
		json.Unmarshal([]byte(ext.String), &cn.ExternalIDs)
	}
	return &cn, nil
}

// Concepts lists concepts whose id starts with prefix ("" for all).
func (c *Catalog) Concepts(x ledger.Execer, prefix string) ([]Concept, error) {
	rows, err := x.Query(`SELECT id, title, kind, coalesce(parent_id,''), owner, status FROM concept
		WHERE (? = '' OR id = ? OR id LIKE ? || '.%') ORDER BY id`, prefix, prefix, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Concept
	for rows.Next() {
		var cn Concept
		rows.Scan(&cn.ID, &cn.Title, &cn.Kind, &cn.ParentID, &cn.Owner, &cn.Status)
		out = append(out, cn)
	}
	return out, rows.Err()
}

// PrereqsOf returns the prerequisite concept ids of a concept.
func (c *Catalog) PrereqsOf(x ledger.Execer, conceptID string) ([]string, error) {
	rows, err := x.Query(`SELECT src FROM concept_edge WHERE dst=? AND type='prereq' ORDER BY src`, conceptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out, rows.Err()
}

// Sources lists installed sources.
type Source struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Version string `json:"version"`
	Origin  string `json:"origin"`
	Notes   int    `json:"notes"`
	Cards   int    `json:"cards"`
}

// Sources lists the installed sources with note and card counts.
func (c *Catalog) Sources(x ledger.Execer) ([]Source, error) {
	rows, err := x.Query(`SELECT s.id, s.type, coalesce(s.version,''), coalesce(s.origin,''),
		(SELECT count(*) FROM note n WHERE n.source_id=s.id AND n.status='active'),
		(SELECT count(*) FROM card cd JOIN note n ON n.id=cd.note_id WHERE n.source_id=s.id AND cd.status='active')
		FROM source s ORDER BY s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Source
	for rows.Next() {
		var s Source
		rows.Scan(&s.ID, &s.Type, &s.Version, &s.Origin, &s.Notes, &s.Cards)
		out = append(out, s)
	}
	return out, rows.Err()
}

// Reset empties the catalog tables, for a rebuild from packs and events.
func (c *Catalog) Reset(x ledger.Execer) error {
	for _, t := range []string{"pack_asset", "card_concept", "card", "note", "kind", "concept_edge", "concept", "source"} {
		if _, err := x.Exec(`DELETE FROM ` + t); err != nil {
			return err
		}
	}
	c.Invalidate()
	return nil
}

// SortedNoteIDs is a helper for tests and listings.
func SortedNoteIDs(ns []*Note) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.ID
	}
	sort.Strings(out)
	return out
}
