// Package catalog holds what can be shown: concepts, kinds, notes and cards,
// and loads them from packs.
//
// A note is one bundle of facts from one origin (a country, a word). A kind
// describes a note's fields and lists templates. A card is one note run
// through one template; it is what gets scheduled, shown and answered.
package catalog

import (
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Exercise types the core can render and grade.
var Exercises = map[string]bool{
	"choice": true, "reveal": true, "typed": true, "cloze": true,
	"order": true, "map": true, "read": true, "fact": true,
}

// Grading modes. Every answer in the ledger was graded by one of these.
// "form" is fuzzy without the typos: accents are forgiven, but a different
// letter is a different word form (quiere for quiero).
var Gradings = map[string]bool{"choice": true, "exact": true, "fuzzy": true, "form": true, "numeric": true, "self": true, "order": true, "none": true}

// Schedules decide when a card comes back.
var Schedules = map[string]bool{"srs": true, "once": true, "daily": true, "never": true}

// FieldTypes are the value types a kind's fields can have.
var FieldTypes = map[string]bool{
	"string": true, "text": true, "image": true, "concept": true, "list": true,
	"url": true, "shape": true, "number": true, "bbox": true,
}

// FieldSpec describes one field of a kind.
type FieldSpec struct {
	Type    string `yaml:"type" json:"type"`
	Key     bool   `yaml:"key,omitempty" json:"key,omitempty"`
	Primary bool   `yaml:"primary,omitempty" json:"primary,omitempty"`
}

// ConceptRef links a card to a concept with a weight (the Q-matrix).
// In YAML it is either a plain pattern string or {id, weight}.
type ConceptRef struct {
	ID     string  `yaml:"id" json:"id"`
	Weight float64 `yaml:"weight,omitempty" json:"weight,omitempty"`
}

// UnmarshalYAML accepts "music.chords.{{family}}" or {id: ..., weight: ...}.
func (c *ConceptRef) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		c.ID, c.Weight = n.Value, 1
		return nil
	}
	type plain ConceptRef
	var p plain
	if err := n.Decode(&p); err != nil {
		return err
	}
	*c = ConceptRef(p)
	if c.Weight == 0 {
		c.Weight = 1
	}
	return nil
}

// OptionsSpec says where a choice exercise draws its distractors from.
type OptionsSpec struct {
	From string `yaml:"from" json:"from"`                     // field shown as each option
	Near string `yaml:"near,omitempty" json:"near,omitempty"` // prefer notes sharing this field's value
	N    int    `yaml:"n,omitempty" json:"n,omitempty"`       // number of distractors (default 3)
}

// MapSpec configures a map exercise.
type MapSpec struct {
	// Groups combine named regions for larger naming boards, not graded cards.
	Groups map[string][]string `yaml:"groups,omitempty" json:"groups,omitempty"`
	Mode   string              `yaml:"mode" json:"mode"`                       // identify | locate
	Shape  string              `yaml:"shape" json:"shape"`                     // field holding the SVG path
	BBox   string              `yaml:"bbox,omitempty" json:"bbox,omitempty"`   // field holding [minx,miny,maxx,maxy]
	Near   string              `yaml:"near,omitempty" json:"near,omitempty"`   // field grouping notes into regions
	Label  string              `yaml:"label,omitempty" json:"label,omitempty"` // field naming each shape
}

// TemplateSpec turns a note into one exercise.
type TemplateSpec struct {
	// GameDeck opts a prompt/answer pair into practice games. GameAliases
	// adds accepted spellings without changing ordinary grading.
	GameDeck    string `yaml:"game_deck,omitempty" json:"game_deck,omitempty"`
	GameAliases string `yaml:"game_aliases,omitempty" json:"game_aliases,omitempty"`
	// PracticeOnly keeps a format example out of mixed rounds and tested history.
	PracticeOnly bool   `yaml:"practice_only,omitempty" json:"practice_only,omitempty"`
	Exercise     string `yaml:"exercise" json:"exercise"`
	// Formats lists every way the card may be asked, such as [typed, choice].
	// Exercise is the default; empty means Exercise is the only format.
	Formats []string `yaml:"formats,omitempty" json:"formats,omitempty"`
	// Judge lets an optional AI judge accept a typed answer that fuzzy
	// matching rejected, such as another name for the same country.
	Judge      bool         `yaml:"judge,omitempty" json:"judge,omitempty"`
	Title      string       `yaml:"title,omitempty" json:"title,omitempty"`
	Prompt     string       `yaml:"prompt,omitempty" json:"prompt,omitempty"`
	Answer     string       `yaml:"answer,omitempty" json:"answer,omitempty"`
	Extra      string       `yaml:"extra,omitempty" json:"extra,omitempty"` // shown after answering
	Hint       string       `yaml:"hint,omitempty" json:"hint,omitempty"`
	Options    *OptionsSpec `yaml:"options,omitempty" json:"options,omitempty"`
	Grading    string       `yaml:"grading,omitempty" json:"grading,omitempty"`
	Tolerance  float64      `yaml:"tolerance,omitempty" json:"tolerance,omitempty"`
	Concepts   []ConceptRef `yaml:"concepts" json:"concepts"`
	Schedule   string       `yaml:"schedule,omitempty" json:"schedule,omitempty"`
	Requires   []string     `yaml:"requires,omitempty" json:"requires,omitempty"`
	Difficulty float64      `yaml:"difficulty,omitempty" json:"difficulty,omitempty"`
	Map        *MapSpec     `yaml:"map,omitempty" json:"map,omitempty"`
	Items      string       `yaml:"items,omitempty" json:"items,omitempty"` // order: list field
	Text       string       `yaml:"text,omitempty" json:"text,omitempty"`   // cloze: text with [[gaps]]
	URL        string       `yaml:"url,omitempty" json:"url,omitempty"`     // read: link
}

// KindSpec is a note shape and its exercises: data, no code.
type KindSpec struct {
	ID        string                  `yaml:"id" json:"id"`
	Version   int                     `yaml:"version" json:"version"`
	Title     string                  `yaml:"title,omitempty" json:"title,omitempty"`
	Fields    map[string]FieldSpec    `yaml:"fields" json:"fields"`
	Templates map[string]TemplateSpec `yaml:"templates" json:"templates"`
}

// KeyField returns the name of the field whose value is the note's stable key.
func (k *KindSpec) KeyField() string {
	for _, n := range k.FieldNames() {
		if k.Fields[n].Key {
			return n
		}
	}
	return ""
}

// PrimaryField returns the field that names a note in the UI.
func (k *KindSpec) PrimaryField() string {
	for _, n := range k.FieldNames() {
		if k.Fields[n].Primary {
			return n
		}
	}
	return k.KeyField()
}

// FieldNames returns the kind's field names in a stable order.
func (k *KindSpec) FieldNames() []string {
	out := make([]string, 0, len(k.Fields))
	for n := range k.Fields {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// TemplateNames returns the kind's template names in a stable order.
func (k *KindSpec) TemplateNames() []string {
	out := make([]string, 0, len(k.Templates))
	for n := range k.Templates {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Validate checks the spec against the core's exercise, grading and
// schedule lists, so a pack can't ship a card the engine can't show.
func (k *KindSpec) Validate() error {
	k.normalize()
	if k.ID == "" || !strings.Contains(k.ID, "/") {
		return fmt.Errorf("kind id %q must look like <pack>/<name>", k.ID)
	}
	if k.Version < 1 {
		return fmt.Errorf("kind %s: version must be 1 or more", k.ID)
	}
	for name, f := range k.Fields {
		if !FieldTypes[f.Type] {
			return fmt.Errorf("kind %s: field %s has unknown type %q", k.ID, name, f.Type)
		}
	}
	if len(k.Templates) == 0 {
		return fmt.Errorf("kind %s: no templates", k.ID)
	}
	for _, name := range k.TemplateNames() {
		t := k.Templates[name]
		if strings.ContainsAny(name, "#: ") {
			return fmt.Errorf("kind %s: template name %q may not contain '#', ':' or spaces", k.ID, name)
		}
		if !Exercises[t.Exercise] {
			return fmt.Errorf("kind %s/%s: unknown exercise %q", k.ID, name, t.Exercise)
		}
		for _, f := range t.FormatList() {
			if !AnswerFormats[f] && len(t.FormatList()) > 1 {
				return fmt.Errorf("kind %s/%s: %q can't be one of several formats; use choice, typed or map", k.ID, name, f)
			}
		}
		if t.GameDeck != "" && (t.Exercise != "typed" && t.Exercise != "reveal" || t.Answer == "" || t.Title == "" && t.Prompt == "" || t.Map != nil || t.EffectiveSchedule() != "srs" || t.PracticeOnly) {
			return fmt.Errorf("kind %s/%s: game decks need a typed or reveal prompt and answer on a regular card", k.ID, name)
		}
		if t.Judge && !t.Allows("typed") {
			return fmt.Errorf("kind %s/%s: judge needs the typed format", k.ID, name)
		}
		if g := t.EffectiveGrading(); !Gradings[g] {
			return fmt.Errorf("kind %s/%s: unknown grading %q", k.ID, name, g)
		}
		if s := t.EffectiveSchedule(); !Schedules[s] {
			return fmt.Errorf("kind %s/%s: unknown schedule %q", k.ID, name, s)
		}
		if len(t.Concepts) == 0 {
			return fmt.Errorf("kind %s/%s: needs at least one concept", k.ID, name)
		}
		for _, f := range append(Placeholders(t.Prompt+" "+t.Answer+" "+t.Extra+" "+t.Text+" "+t.URL+" "+t.Title+" "+t.Hint+" "+t.GameAliases), t.Requires...) {
			if _, ok := k.Fields[f]; !ok {
				return fmt.Errorf("kind %s/%s: refers to unknown field %q", k.ID, name, f)
			}
		}
		formats := t.FormatList()
		if t.Map != nil && !t.Allows("map") {
			formats = append(formats, "map") // a map shown beside a typed or choice answer
		}
		for _, f := range formats {
			if err := k.validateFormat(name, t, f); err != nil {
				return err
			}
		}
	}
	return nil
}

func (k *KindSpec) validateFormat(name string, t TemplateSpec, format string) error {
	switch format {
	case "typed":
		if t.Answer == "" {
			return fmt.Errorf("kind %s/%s: typed needs answer", k.ID, name)
		}
	case "choice":
		if t.Options == nil || t.Options.From == "" {
			return fmt.Errorf("kind %s/%s: choice needs options.from", k.ID, name)
		}
	case "map":
		if t.Map == nil || t.Map.Shape == "" || (t.Map.Mode != "identify" && t.Map.Mode != "locate") {
			return fmt.Errorf("kind %s/%s: map needs map.shape and map.mode identify|locate", k.ID, name)
		}
		if t.Map.Mode == "identify" && (t.Options == nil || t.Options.From == "") {
			return fmt.Errorf("kind %s/%s: identify maps need options.from", k.ID, name)
		}
	case "order":
		if t.Items == "" || k.Fields[t.Items].Type != "list" {
			return fmt.Errorf("kind %s/%s: order needs items naming a list field", k.ID, name)
		}
	case "cloze":
		if t.Text == "" {
			return fmt.Errorf("kind %s/%s: cloze needs text with a [[gap]]", k.ID, name)
		}
	case "read":
		if t.URL == "" {
			return fmt.Errorf("kind %s/%s: read needs url", k.ID, name)
		}
	}
	return nil
}

// AnswerFormats are the exercises a template may offer several of.
var AnswerFormats = map[string]bool{"choice": true, "typed": true, "map": true}

// FormatList returns the formats a template can be asked in, the default
// (Exercise) first.
func (t TemplateSpec) FormatList() []string {
	out := []string{t.Exercise}
	for _, f := range t.Formats {
		if f != t.Exercise {
			out = append(out, f)
		}
	}
	return out
}

// Allows reports whether the template can be asked in format f.
func (t TemplateSpec) Allows(f string) bool {
	for _, x := range t.FormatList() {
		if x == f {
			return true
		}
	}
	return false
}

// GradingFor returns how an answer in format f is graded. An explicit
// grading applies to the template's default format.
func (t TemplateSpec) GradingFor(f string) string {
	if f == "" || f == t.Exercise {
		return t.EffectiveGrading()
	}
	return TemplateSpec{Exercise: f}.EffectiveGrading()
}

// EffectiveGrading returns the template's grading, defaulted by exercise.
func (t TemplateSpec) EffectiveGrading() string {
	if t.Grading != "" {
		return t.Grading
	}
	switch t.Exercise {
	case "choice", "map":
		return "choice"
	case "typed", "cloze":
		return "fuzzy"
	case "reveal":
		return "self"
	case "order":
		return "order"
	default:
		return "none"
	}
}

// EffectiveSchedule returns the template's schedule, defaulted by exercise.
func (t TemplateSpec) EffectiveSchedule() string {
	if t.Schedule != "" {
		return t.Schedule
	}
	switch t.Exercise {
	case "read", "fact":
		return "once"
	default:
		return "srs"
	}
}

// normalize fills in what a template may leave out. Replay relies on it, so
// it must keep giving old kinds the same result.
func (k *KindSpec) normalize() {
	for name, t := range k.Templates {
		if t.Exercise == "" && len(t.Formats) > 0 {
			t.Exercise = t.Formats[0]
			k.Templates[name] = t
		}
	}
}

// Validate checks a batch's kinds against today's authoring rules. Call it
// before publishing, never on replay: rules get stricter, and a kind that was
// accepted once must stay readable.
func (b NoteBatch) Validate() error {
	for i := range b.Kinds {
		if err := b.Kinds[i].Validate(); err != nil {
			return err
		}
	}
	return nil
}
