package engine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/kylegrover/boredroom/core/exercise"
	"github.com/kylegrover/boredroom/core/ledger"
)

const (
	outlinePlaces = "assets/outline-places.json"
	outlineWorld  = "assets/outline-world.svg"
)

var ErrUnknownPlace = errors.New("unknown or ambiguous place")

type OutlinePoint struct {
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
}

// Keep both the original guess and the feedback actually shown. An empty
// direction is valid for coincident or antipodal points.
type OutlineFix struct {
	OutlinePoint
	KM        int    `json:"km"`
	Direction string `json:"direction"`
}

type placeIndex struct {
	names []string
	byKey map[string]OutlinePoint
	lands map[string]Land            // places that list land borders
	pairs func() map[int][][2]string // chainPairs, worked out once
}

// Land is the optional part of a place that border chains use. Shape and Box
// share the world map's units: longitude, and latitude negated.
type Land struct {
	Lat, Lon float64
	Borders  []string
	Shape    string
	Box      []float64 // left, top, right, bottom
}

var landShape = regexp.MustCompile(`^M[MLZ0-9. -]+$`)

func parsePlaces(b []byte) (*placeIndex, error) {
	var rows []struct {
		Name    string    `json:"name"`
		Aliases []string  `json:"aliases"`
		Lat     *float64  `json:"lat"`
		Lon     *float64  `json:"lon"`
		Borders []string  `json:"borders"`
		Shape   string    `json:"shape"`
		Box     []float64 `json:"box"`
	}
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, err
	}
	if len(rows) < 2 || len(rows) > 1000 {
		return nil, errors.New("expected 2 to 1000 places")
	}
	idx := &placeIndex{byKey: make(map[string]OutlinePoint), lands: make(map[string]Land)}
	for _, r := range rows {
		if r.Lat == nil || r.Lon == nil || math.Abs(*r.Lat) > 90 || math.Abs(*r.Lon) > 180 {
			return nil, fmt.Errorf("invalid coordinates for %q", r.Name)
		}
		if strings.TrimSpace(r.Name) != r.Name || len(r.Name) > 256 || len([]rune(r.Name)) > 100 || slices.Contains(idx.names, r.Name) {
			return nil, fmt.Errorf("invalid or duplicate name %q", r.Name)
		}
		point := OutlinePoint{r.Name, *r.Lat, *r.Lon}
		idx.names = append(idx.names, r.Name)
		if len(r.Borders) > 0 {
			if !landShape.MatchString(r.Shape) || len(r.Box) != 4 || r.Box[0] >= r.Box[2] || r.Box[1] >= r.Box[3] {
				return nil, fmt.Errorf("%q lists borders without a valid shape and box", r.Name)
			}
			idx.lands[r.Name] = Land{*r.Lat, *r.Lon, r.Borders, r.Shape, r.Box}
		}
		for _, name := range append(r.Aliases, r.Name) {
			key := exercise.AnswerKey(name)
			if key == "" {
				return nil, fmt.Errorf("empty name or alias for %q", r.Name)
			}
			if prev, ok := idx.byKey[key]; ok && prev.Name != r.Name {
				idx.byKey[key] = OutlinePoint{} // Ask for a specific name, even if one candidate is the answer.
			} else {
				idx.byKey[key] = point
			}
		}
	}
	for _, name := range idx.names {
		if idx.resolve(name).Name != name {
			return nil, fmt.Errorf("ambiguous display name %q", name)
		}
	}
	for name, land := range idx.lands {
		for i, other := range land.Borders {
			if other == name || slices.Contains(land.Borders[:i], other) || !slices.Contains(idx.lands[other].Borders, name) {
				return nil, fmt.Errorf("border %q – %q must be listed once on both sides", name, other)
			}
		}
	}
	slices.Sort(idx.names)
	return idx, nil
}

func (idx *placeIndex) resolve(name string) OutlinePoint {
	return idx.byKey[exercise.AnswerKey(name)]
}

func (p *Outline) places(x ledger.Execer) (*placeIndex, error) {
	return loadPlaces(x, p.Pack, p.Revision)
}

// A pack without the optional index, or a card outside it, still supports
// the original free-text game. Never change rules on an existing start.
func (p *Outline) enableCompass(x ledger.Execer) error {
	idx, err := p.places(x)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	target := idx.resolve(p.Answers[0])
	if target.Name == p.Answers[0] {
		p.Rules = "outline/v2"
		p.Target = &target
	}
	return nil
}

// Suggestions are the same for every target in a pack revision.
func (e *Engine) OutlineNames(p *Outline) ([]string, error) {
	idx, err := p.places(e.DB)
	if err != nil {
		return nil, err
	}
	return idx.names, nil
}

func (p *Outline) compassGuess(x ledger.Execer, guess string) (bool, error) {
	idx, err := p.places(x)
	if err != nil {
		return false, err
	}
	from := idx.resolve(guess)
	if from.Name == "" {
		return false, ErrUnknownPlace
	}
	for _, fix := range p.Progress.Fixes {
		if fix.Name == from.Name {
			return false, ErrRepeatedGuess
		}
	}
	p.Progress.Fixes = append(p.Progress.Fixes, bearing(from, *p.Target))
	return from.Name == p.Target.Name, nil
}

// Great-circle distance and initial bearing. The periodic longitude terms
// handle crossings of the date line without picking the long way around.
func bearing(from, to OutlinePoint) OutlineFix {
	const radians = math.Pi / 180
	a, b, d := from.Lat*radians, to.Lat*radians, (to.Lon-from.Lon)*radians
	east := math.Cos(b) * math.Sin(d)
	north := math.Cos(a)*math.Sin(b) - math.Sin(a)*math.Cos(b)*math.Cos(d)
	dot := math.Sin(a)*math.Sin(b) + math.Cos(a)*math.Cos(b)*math.Cos(d)
	cross := math.Hypot(east, north)
	fix := OutlineFix{OutlinePoint: from, KM: int(math.Round(6371 * math.Atan2(cross, dot)))}
	if cross > 1e-12 && math.Abs(from.Lat) != 90 {
		sector := int(math.Round(math.Atan2(east, north) / (math.Pi / 4)))
		fix.Direction = [...]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}[(sector+8)%8]
	}
	return fix
}
