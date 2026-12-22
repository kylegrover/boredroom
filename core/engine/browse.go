package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kylegrover/boredroom/core/catalog"
	"github.com/kylegrover/boredroom/core/exercise"
)

// NoteView is a note laid out for reading rather than practice.
type NoteView struct {
	ID     string      `json:"id"`
	Kind   string      `json:"kind"`
	Title  string      `json:"title"`
	Image  string      `json:"image,omitempty"`
	Fields []FieldView `json:"fields,omitempty"`
}

// FieldView is one labelled value of a note.
type FieldView struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	URL   bool   `json:"url,omitempty"`
	// Long text (a reading) is shown folded.
	Long bool `json:"long,omitempty"`
}

// Fields a reader doesn't need: ids for other systems.
var browseHidden = map[string]bool{"wikidata": true, "code": true, "iso": true, "batch": true, "band": true, "skill": true}

// readable turns cloze markup ("Yo [[fui::ir]] al cine") into plain text
// with the gap's answer kept: "Yo fui al cine".
func readable(s string) string {
	for {
		i := strings.Index(s, "[[")
		j := strings.Index(s, "]]")
		if i < 0 || j < i {
			return s
		}
		gap, _, _ := strings.Cut(s[i+2:j], "::")
		s = s[:i] + gap + s[j+2:]
	}
}

// maxBrowseFields keeps a browse row short; the rest is one click away
// in practice.
const maxBrowseFields = 4

// View lays out a note for reading: its primary field as the title, its
// first image, and a few plain fields.
func (e *Engine) View(n *catalog.Note) (*NoteView, error) {
	k, err := e.Cat.Kind(e.DB, n.KindID)
	if err != nil {
		return nil, err
	}
	primary := k.PrimaryField()
	v := &NoteView{ID: n.ID, Kind: k.Title, Title: readable(catalog.FieldString(n.Fields[primary]))}
	if v.Kind == "" {
		v.Kind = k.ID
	}
	// Values already on show, so a list that only repeats one (glosses next
	// to meaning, accepted spellings next to the word) can be left out.
	shown := map[string]bool{strings.ToLower(v.Title): true}
	for _, name := range k.FieldNames() {
		if f := k.Fields[name]; f.Type != "list" {
			shown[strings.ToLower(catalog.First(catalog.FieldString(n.Fields[name])))] = true
		}
	}
	for _, name := range k.FieldNames() {
		f := k.Fields[name]
		val := catalog.FieldString(n.Fields[name])
		if name == primary || val == "" || f.Key || browseHidden[name] {
			continue
		}
		val = readable(val)
		if f.Type == "list" && shown[strings.ToLower(catalog.First(val))] {
			continue
		}
		// "Pacific | Pacific Ocean | The Pacific" are accepted answers; one reads better.
		if f.Type == "string" || f.Type == "text" {
			if alts := catalog.Alternatives(val); len(alts) > 1 && len(val) < 200 {
				val = alts[0]
			}
		}
		switch f.Type {
		case "image":
			if v.Image == "" {
				v.Image = exercise.AssetURL(n, val)
			}
		case "string", "text", "number", "list", "url":
			if len(v.Fields) < maxBrowseFields {
				if f.Type == "list" {
					val = strings.Join(catalog.Alternatives(val), ", ")
				}
				if f.Type == "number" {
					val = groupDigits(val)
				}
				v.Fields = append(v.Fields, FieldView{Name: catalog.Humanize(name), Value: val, URL: f.Type == "url", Long: len(val) > 220})
			}
		}
	}
	return v, nil
}

// Browse lists the active notes that have a card under topic (the concept
// or any below it), at most limit of them, and whether there are more.
func (e *Engine) Browse(topic string, limit int) ([]NoteView, bool, error) {
	if !catalog.ValidConceptID(topic) {
		return nil, false, fmt.Errorf("unknown topic %q", topic)
	}
	rows, err := e.DB.Query(`SELECT DISTINCT n.id FROM note n
		JOIN card c ON c.note_id=n.id AND c.status='active'
		JOIN card_concept cc ON cc.card_id=c.id
		WHERE n.status='active' AND (cc.concept_id=? OR cc.concept_id LIKE ?)
		ORDER BY n.id LIMIT ?`, topic, topic+".%", limit+1)
	if err != nil {
		return nil, false, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, false, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	more := len(ids) > limit
	if more {
		ids = ids[:limit]
	}
	out := make([]NoteView, 0, len(ids))
	for _, id := range ids {
		n, err := e.Cat.Note(e.DB, id)
		if err != nil {
			return nil, false, err
		}
		v, err := e.View(n)
		if err != nil {
			continue // a note whose kind is gone; skip it rather than fail the page
		}
		out = append(out, *v)
	}
	// By name as a reader expects (accents and case ignored), not by key.
	fold := func(s string) string {
		s = strings.ToLower(s)
		for _, p := range []string{"el ", "la ", "los ", "las ", "the "} {
			s = strings.TrimPrefix(s, p)
		}
		return exercise.Fold(s)
	}
	slices.SortStableFunc(out, func(a, b NoteView) int { return strings.Compare(fold(a.Title), fold(b.Title)) })
	return out, more, nil
}

// Fact is a short thing to read on the home page.
type Fact struct {
	Text   string `json:"text"`
	Source string `json:"source,omitempty"`
	Topic  string `json:"topic,omitempty"`
}

// RandomFact picks one active fact card at random, or nil when there are
// none.
func (e *Engine) RandomFact() (*Fact, error) {
	var cardID string
	err := e.DB.QueryRow(`SELECT id FROM card WHERE status='active' AND exercise='fact'
		ORDER BY random() LIMIT 1`).Scan(&cardID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c, err := e.Cat.Card(e.DB, cardID)
	if err != nil {
		return nil, err
	}
	n, err := e.Cat.Note(e.DB, c.NoteID)
	if err != nil {
		return nil, err
	}
	k, err := e.Cat.Kind(e.DB, n.KindID)
	if err != nil {
		return nil, err
	}
	t, ok := k.Templates[c.Template]
	if !ok {
		return nil, nil
	}
	f := &Fact{Text: catalog.Expand(t.Prompt, n.Fields), Source: catalog.Expand(t.Extra, n.Fields)}
	if len(c.Concepts) > 0 {
		f.Topic = c.Concepts[0].ID
	}
	return f, nil
}

// groupDigits puts commas in whole numbers of five digits or more. Shorter
// ones may be years.
func groupDigits(s string) string {
	digits := strings.TrimPrefix(s, "-")
	if len(digits) < 5 || strings.Trim(digits, "0123456789") != "" {
		return s
	}
	sign := len(s) - len(digits) // fixed before commas lengthen s
	for i := len(s) - 3; i > sign; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
