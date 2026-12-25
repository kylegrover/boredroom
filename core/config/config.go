// Package config keeps settings as config_set events in the ledger, with the
// current values projected into d_config. YAML is only a way in and out.
package config

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

// Defaults are the values used for keys nobody has set. Keys are dotted
// paths; a value may be a scalar, a list, or (for MapKeys) a map.
var Defaults = map[string]any{
	"timezone":                 "",
	"session.size":             5.0,
	"session.daily_due_target": 40.0,
	"session.new_per_day":      20.0,
	"session.target_success":   []any{0.70, 0.85},
	"session.learn_first":      []any{},
	"session.resume_minutes":   30.0,
	"session.default_interest": 0.5,
	"memory.desired_retention": 0.90,
	"memory.maximum_interval":  36500.0,
	"backup.keep_daily":        14.0,
	"backup.hour":              4.0,
	"interests":                map[string]any{},
	"formats":                  map[string]any{},
	"judge.enabled":            true,
	"judge.model":              "claude-haiku-5-5",
	"games.daily_outline":      "",
	"games.higher_lower":       "",
	"home.panels":              []any{"continue", "daily", "thread", "start", "arcade", "topics", "today", "fact", "browse", "saved"},
}

// MapKeys are keys whose value is a whole map, set in one event. Their map
// keys may contain dots (concept prefixes), so they are not flattened.
var MapKeys = map[string]bool{"interests": true, "formats": true}

// AnswerFormats are the values a formats entry may list.
var AnswerFormats = map[string]bool{"typed": true, "choice": true, "map": true, "mix": true}

// Help describes the known keys, for the settings page and config show.
var Help = map[string]string{
	"timezone":                 "IANA time zone for day boundaries; empty uses the server's",
	"session.size":             "cards per session",
	"session.daily_due_target": "above this many due by tomorrow, the home page question is offered as practice instead of adding a review; rounds use new_per_day",
	"session.new_per_day":      "most new cards to introduce in one day",
	"session.target_success":   "predicted success band for new and frontier cards",
	"session.learn_first":      "topics whose new game-deck cards are taught, in a round or Learn a batch, before rounds check them, e.g. [music.chords]",
	"session.resume_minutes":   "reopening the page within this many minutes continues the last session",
	"session.default_interest": "weight for subjects not listed under interests",
	"memory.desired_retention": "FSRS target recall probability",
	"memory.maximum_interval":  "longest gap between reviews, in days",
	"backup.keep_daily":        "daily backups to keep (the first of each month is kept too)",
	"backup.hour":              "local hour of the daily backup",
	"interests":                "concept prefix to weight 0..1, e.g. music.chords: 0.9",
	"formats":                  "concept prefix to answer formats in order of preference (typed, choice, map, mix), e.g. music.chords: typed",
	"judge.enabled":            "let an AI judge accept other names for typed answers, when an API key is set",
	"judge.model":              "model the AI judge uses",
	"games.higher_lower":       "template with a number as its answer (kind#template); empty disables the game",
	"games.daily_outline":      "country outline picture template (kind#template); empty disables new puzzles",
	"home.panels":              "home page panels in order; leave one out to hide it",
}

// Model projects config_set events into d_config.
type Model struct{}

func (Model) ID() string   { return "config" }
func (Model) Version() int { return 1 }

func (Model) Reset(tx *sql.Tx) error {
	_, err := tx.Exec(`DROP TABLE IF EXISTS d_config;
		CREATE TABLE d_config (key TEXT PRIMARY KEY, value TEXT NOT NULL, set_by TEXT NOT NULL, set_at INTEGER NOT NULL)`)
	return err
}

// Change is the payload of a config_set event.
type Change struct {
	Key string `json:"key"`
	Old any    `json:"old"`
	New any    `json:"new"` // nil removes the key (back to the default)
}

func (Model) Apply(tx *sql.Tx, ev *ledger.Event) error {
	if ev.Verb != ledger.ConfigSet {
		return nil
	}
	var c Change
	if err := ev.DataInto(&c); err != nil {
		return err
	}
	if c.New == nil {
		_, err := tx.Exec(`DELETE FROM d_config WHERE key=?`, c.Key)
		return err
	}
	b, _ := json.Marshal(c.New)
	_, err := tx.Exec(`INSERT INTO d_config(key, value, set_by, set_at) VALUES (?,?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, set_by=excluded.set_by, set_at=excluded.set_at`,
		c.Key, string(b), ev.Actor, ev.TS)
	return err
}

// Current returns every key that has been set, with its value.
func Current(x ledger.Execer) (map[string]any, error) {
	rows, err := x.Query(`SELECT key, value FROM d_config ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var k, v string
		rows.Scan(&k, &v)
		var val any
		json.Unmarshal([]byte(v), &val)
		out[k] = val
	}
	return out, rows.Err()
}

// Effective returns the defaults overlaid with every set key.
func Effective(x ledger.Execer) (map[string]any, error) {
	cur, err := Current(x)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for k, v := range Defaults {
		out[k] = v
	}
	for k, v := range cur {
		out[k] = v
	}
	return out, nil
}

// Get returns a key's value, or its default.
func Get(x ledger.Execer, key string) any {
	var v string
	if err := x.QueryRow(`SELECT value FROM d_config WHERE key=?`, key).Scan(&v); err == nil {
		var val any
		if json.Unmarshal([]byte(v), &val) == nil {
			return val
		}
	}
	return Defaults[key]
}

// Float returns a numeric key.
func Float(x ledger.Execer, key string) float64 {
	switch v := Get(x, key).(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	if d, ok := Defaults[key].(float64); ok {
		return d
	}
	return 0
}

// String returns a string key.
func String(x ledger.Execer, key string) string {
	s, _ := Get(x, key).(string)
	return s
}

// Floats returns a list-of-numbers key.
func Floats(x ledger.Execer, key string) []float64 {
	l, _ := Get(x, key).([]any)
	var out []float64
	for _, e := range l {
		if f, ok := e.(float64); ok {
			out = append(out, f)
		}
	}
	return out
}

// Interests returns the interests map as concept prefix -> weight.
func Interests(x ledger.Execer) map[string]float64 {
	out := map[string]float64{}
	m, _ := Get(x, "interests").(map[string]any)
	for k, v := range m {
		if f, ok := v.(float64); ok {
			out[k] = f
		}
	}
	return out
}

// Formats returns the formats map as concept prefix -> formats in order.
func Formats(x ledger.Execer) map[string][]string {
	out := map[string][]string{}
	m, _ := Get(x, "formats").(map[string]any)
	for k, v := range m {
		if l, err := formatList(v); err == nil {
			out[k] = l
		}
	}
	return out
}

func formatList(v any) ([]string, error) {
	var out []string
	switch x := v.(type) {
	case string:
		out = []string{x}
	case []any:
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("must be a format name or a list of them")
			}
			out = append(out, s)
		}
	default:
		return nil, fmt.Errorf("must be a format name or a list of them")
	}
	for _, f := range out {
		if !AnswerFormats[f] {
			return nil, fmt.Errorf("unknown format %q (use typed, choice, map or mix)", f)
		}
	}
	return out, nil
}

// Bool returns a true/false setting.
func Bool(x ledger.Execer, key string) bool {
	b, _ := Get(x, key).(bool)
	return b
}

// Strings returns a list setting as text.
func Strings(x ledger.Execer, key string) []string {
	var out []string
	l, _ := Get(x, key).([]any)
	for _, e := range l {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Location returns the configured time zone, or the server's.
func Location(x ledger.Execer) *time.Location {
	if tz := String(x, "timezone"); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return time.Local
}

// Validate checks a value against the default's type for known keys.
func Validate(key string, v any) error {
	if v == nil {
		return nil
	}
	def, known := Defaults[key]
	if !known {
		if strings.HasPrefix(key, "x.") || strings.HasPrefix(key, "agent.") || strings.HasPrefix(key, "connectors.") {
			return nil // plugin and future settings
		}
		return fmt.Errorf("unknown config key %q", key)
	}
	switch def.(type) {
	case float64:
		f, ok := v.(float64)
		if !ok {
			return fmt.Errorf("%s must be a number", key)
		}
		if f < 0 {
			return fmt.Errorf("%s may not be negative", key)
		}
	case string:
		if _, ok := v.(string); !ok {
			return fmt.Errorf("%s must be text", key)
		}
		if key == "timezone" && v.(string) != "" {
			if _, err := time.LoadLocation(v.(string)); err != nil {
				return fmt.Errorf("timezone: %w", err)
			}
		}
	case bool:
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s must be true or false", key)
		}
	case []any:
		l, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s must be a list", key)
		}
		if key == "home.panels" || key == "session.learn_first" {
			for _, e := range l {
				if s, ok := e.(string); !ok || s == "" {
					return fmt.Errorf("%s must be a list of names", key)
				}
			}
		}
	case map[string]any:
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must be a map", key)
		}
		if key == "formats" {
			for k, f := range m {
				if _, err := formatList(f); err != nil {
					return fmt.Errorf("formats.%s: %w", k, err)
				}
			}
		}
		if key == "interests" {
			for k, w := range m {
				f, ok := w.(float64)
				if !ok || f < 0 || f > 1 {
					return fmt.Errorf("interests.%s must be a number from 0 to 1", k)
				}
			}
		}
	}
	return nil
}

// Diff turns a desired flat config into changes against the current one.
// With replace, keys missing from desired are removed.
func Diff(current, desired map[string]any, replace bool) ([]Change, error) {
	var out []Change
	keys := make([]string, 0, len(desired))
	for k := range desired {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := desired[k]
		if err := Validate(k, v); err != nil {
			return nil, err
		}
		old, had := current[k]
		if had && reflect.DeepEqual(old, v) {
			continue
		}
		if !had && reflect.DeepEqual(Defaults[k], v) {
			continue // setting a key to its default changes nothing
		}
		out = append(out, Change{Key: k, Old: old, New: v})
	}
	if replace {
		var gone []string
		for k := range current {
			if _, ok := desired[k]; !ok {
				gone = append(gone, k)
			}
		}
		sort.Strings(gone)
		for _, k := range gone {
			out = append(out, Change{Key: k, Old: current[k], New: nil})
		}
	}
	return out, nil
}

// Emit writes one config_set event per change.
func Emit(tx *model.Tx, actor string, changes []Change) error {
	for _, c := range changes {
		e := &ledger.Event{Actor: actor, Verb: ledger.ConfigSet}
		e.SetData(c)
		if err := tx.Emit(e); err != nil {
			return err
		}
	}
	return nil
}

// Flatten turns nested YAML into dotted keys. Lists and MapKeys stay whole.
func Flatten(nested map[string]any) map[string]any {
	out := map[string]any{}
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			if sub, ok := v.(map[string]any); ok && !MapKeys[key] {
				walk(key, sub)
				continue
			}
			out[key] = normalize(v)
		}
	}
	walk("", nested)
	return out
}

// normalize converts YAML-decoded values to the JSON shapes stored in d_config.
func normalize(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	json.Unmarshal(b, &out)
	return out
}

// Unflatten turns dotted keys back into nested maps for YAML export.
func Unflatten(flat map[string]any) map[string]any {
	out := map[string]any{}
	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts := strings.Split(k, ".")
		m := out
		for _, p := range parts[:len(parts)-1] {
			sub, ok := m[p].(map[string]any)
			if !ok {
				sub = map[string]any{}
				m[p] = sub
			}
			m = sub
		}
		m[parts[len(parts)-1]] = flat[k]
	}
	return out
}

// ParseYAML reads a config file into flat keys.
func ParseYAML(b []byte) (map[string]any, error) {
	var nested map[string]any
	if err := yaml.Unmarshal(b, &nested); err != nil {
		return nil, err
	}
	if nested == nil {
		nested = map[string]any{}
	}
	return Flatten(nested), nil
}

// ToYAML writes flat keys as a nested YAML document.
func ToYAML(flat map[string]any, header string) ([]byte, error) {
	var buf bytes.Buffer
	if header != "" {
		for _, l := range strings.Split(strings.TrimRight(header, "\n"), "\n") {
			buf.WriteString("# " + l + "\n")
		}
	}
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if len(flat) == 0 {
		buf.WriteString("{}\n")
		return buf.Bytes(), nil
	}
	if err := enc.Encode(Unflatten(flat)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
