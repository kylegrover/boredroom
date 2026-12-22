package engine

import (
	"database/sql"
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kylegrover/boredroom/core/catalog"
)

var ErrNoPlace = errors.New("no such place")

// PlacePage gathers what the catalog holds about one place on the world map.
type PlacePage struct {
	Place   WorldPlace
	Layers  []WorldLayer
	Topic   string // a concept only this place's cards have; empty if none
	Images  []string
	Fields  []FieldView
	Borders []PlaceLink
	Related []RelatedNote
}

type PlaceLink struct{ ID, Name string }

// RelatedNote is a note that names the place. Until one of its cards has
// been answered or shown, only the question is given.
type RelatedNote struct {
	Title  string
	Seen   bool
	Fields []FieldView
}

// PlacePage reads only; opening a page records nothing.
func (e *Engine) PlacePage(id string) (*PlacePage, error) {
	w, err := e.World()
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, ErrNoPlace
	}
	i := slices.IndexFunc(w.Places, func(p WorldPlace) bool { return p.ID == id })
	if i < 0 {
		return nil, ErrNoPlace
	}
	p := &PlacePage{Place: w.Places[i], Layers: w.Layers}
	for _, nid := range p.Place.Notes {
		n, err := e.Cat.Note(e.DB, nid)
		if err != nil {
			return nil, err
		}
		v, err := e.View(n)
		if err != nil {
			return nil, err
		}
		if v.Image != "" {
			p.Images = append(p.Images, v.Image)
		}
		p.Fields = append(p.Fields, v.Fields...)
	}
	p.Fields = distinctFields(p.Place.Name, p.Fields)
	if p.Topic, err = e.ownTopic(p.Place.Notes); err != nil {
		return nil, err
	}
	_, _, idx, err := chainSource(e.DB)
	if err != nil && !errors.Is(err, ErrNoChain) {
		return nil, err
	}
	if idx != nil {
		for _, name := range idx.lands[p.Place.Name].Borders {
			if j := slices.IndexFunc(w.Places, func(x WorldPlace) bool { return x.Name == name }); j >= 0 {
				p.Borders = append(p.Borders, PlaceLink{w.Places[j].ID, name})
			}
		}
	}
	p.Related, err = e.relatedNotes(w, p.Place.Name)
	return p, err
}

// distinctFields keeps the first value under each label. It drops the
// place's own name and a sentence that only restates another field
// ("Capital: Rome." beside a Capital field).
func distinctFields(place string, in []FieldView) []FieldView {
	said := map[string]bool{}
	for _, f := range in {
		said[f.Name+": "+f.Value+"."] = true
	}
	var out []FieldView
	for _, f := range in {
		if f.Value == place || said[f.Value] || slices.ContainsFunc(out, func(o FieldView) bool { return o.Name == f.Name || o.Value == f.Value }) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (e *Engine) ownTopic(notes []string) (string, error) {
	for _, n := range notes {
		var id string
		err := e.DB.QueryRow(`SELECT cc.concept_id FROM card_concept cc JOIN card c ON c.id=cc.card_id
 WHERE c.note_id=? AND c.status='active' AND c.schedule='srs' AND NOT EXISTS(
  SELECT 1 FROM card_concept o JOIN card oc ON oc.id=o.card_id WHERE o.concept_id=cc.concept_id AND oc.note_id<>c.note_id AND oc.status='active')
 ORDER BY cc.concept_id LIMIT 1`, n).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		return id, err
	}
	return "", nil
}

func (e *Engine) relatedNotes(w *World, name string) ([]RelatedNote, error) {
	// Names that contain this one ("Equatorial Guinea") are blanked first.
	var longer []string
	onMap := map[string]bool{}
	for _, p := range w.Places {
		if p.Name != name && strings.Contains(p.Name, name) {
			longer = append(longer, p.Name)
		}
		for _, n := range p.Notes {
			onMap[n] = true
		}
	}
	sort.Slice(longer, func(i, j int) bool { return len(longer[i]) > len(longer[j]) })
	names := func(s string) bool {
		for _, l := range longer {
			s = strings.ReplaceAll(s, l, "\x00")
		}
		return containsName(s, name)
	}
	seen, err := outlineIDs(e.DB, `SELECT DISTINCT note_id FROM event WHERE note_id IS NOT NULL AND verb IN ('answered','revealed','finished')`)
	if err != nil {
		return nil, err
	}
	kinds, err := outlineIDs(e.DB, `SELECT DISTINCT kind_id FROM note WHERE status='active' ORDER BY kind_id`)
	if err != nil {
		return nil, err
	}
	var out []RelatedNote
	for _, kind := range kinds {
		k, err := e.Cat.Kind(e.DB, kind)
		if err != nil {
			return nil, err
		}
		notes, err := e.Cat.NotesOfKind(e.DB, kind)
		if err != nil {
			return nil, err
		}
		primary := k.PrimaryField()
		for _, n := range notes {
			if onMap[n.ID] {
				continue
			}
			title := catalog.FieldString(n.Fields[primary])
			if !slices.Contains(seen, n.ID) {
				// A match anywhere else would give the answer away, and so
				// would filling in a gap.
				if names(title) && !strings.Contains(title, "[[") {
					out = append(out, RelatedNote{Title: title})
				}
				continue
			}
			hit := false
			for _, f := range k.FieldNames() {
				if t := k.Fields[f].Type; (t == "string" || t == "text") && names(readable(catalog.FieldString(n.Fields[f]))) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
			v, err := e.View(n)
			if err != nil {
				return nil, err
			}
			out = append(out, RelatedNote{Title: v.Title, Seen: true, Fields: v.Fields})
		}
	}
	return out, nil
}

// containsName reports whether s has name as whole words.
func containsName(s, name string) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for from := 0; name != ""; {
		i := strings.Index(s[from:], name)
		if i < 0 {
			return false
		}
		i += from
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		after, _ := utf8.DecodeRuneInString(s[i+len(name):])
		if !word(before) && !word(after) {
			return true
		}
		from = i + len(name)
	}
	return false
}
