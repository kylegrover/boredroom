package fsrs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	gofsrs "github.com/open-spaced-repetition/go-fsrs/v3"

	"github.com/kylegrover/boredroom/core/config"
	"github.com/kylegrover/boredroom/core/ledger"
	"github.com/kylegrover/boredroom/core/model"
)

const implementation = "go-fsrs/v3@v3.3.1"

// Profile is stored inline so a review can be interpreted without today's
// configuration, defaults or a separately voidable settings event. Its ID
// hashes the typed JSON, independent of the card and the resulting due date.
type Profile struct {
	Policy         string             `json:"policy"`
	Implementation string             `json:"implementation,omitempty"`
	Parameters     *gofsrs.Parameters `json:"parameters,omitempty"`
	Zone           string             `json:"zone,omitempty"`
}

func (p Profile) id() (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

// Decision records what was scheduled at the time of the observation.
// A correction can change the projection, never this original decision.
type Decision struct {
	Profile   Profile       `json:"profile"`
	ProfileID string        `json:"profile_id"`
	Rating    gofsrs.Rating `json:"rating,omitempty"`
	DueMS     *int64        `json:"due_ms,omitempty"`
}

// These policy versions cover event eligibility and the rating mapping,
// separately from the version of the FSRS implementation.
func policy(ev *ledger.Event, schedule string, evidence model.Evidence) (string, gofsrs.Rating) {
	if evidence.Kind != "independent" && evidence.Kind != "engagement" && evidence.Kind != "exposure" || ev.Verb == ledger.Revealed {
		return "none/v1", 0
	}
	switch schedule {
	case "once":
		if ev.Verb == ledger.Answered || ev.Verb == ledger.Finished {
			return "done/v1", 0
		}
	case "daily":
		if ev.Verb == ledger.Answered || ev.Verb == ledger.Finished {
			return "daily/v1", 0
		}
	case "srs":
		if r := ratingFor(ev); r != 0 {
			return "srs/v1", r
		}
	}
	return "none/v1", 0
}

// Decide runs inside the same write as the outcome, after grading and before
// appending. Daily boundaries don't depend on any previous review, so pin
// the instant as well as the zone (including when the host supplies it).
func Decide(x ledger.Execer, ev *ledger.Event, schedule string) (Decision, error) {
	var d Decision
	evidence, err := model.EvidenceFor(ev)
	if err != nil {
		return d, err
	}
	d.Profile.Policy, d.Rating = policy(ev, schedule, evidence)
	switch d.Profile.Policy {
	case "daily/v1":
		loc := config.Location(x)
		t := ev.Time().In(loc)
		next := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
		d.Profile.Zone = loc.String()
		if loc == time.Local {
			d.Profile.Zone = next.Format("MST -07:00")
		}
		d.DueMS = ledger.Int64(next.UnixMilli())
	case "srs/v1":
		p, err := params(x)
		if err != nil {
			return d, err
		}
		d.Profile.Implementation = implementation
		d.Profile.Parameters = &p
		c, err := d.next(x, ev)
		if err != nil {
			return d, err
		}
		d.DueMS = ledger.Int64(c.Due.UnixMilli())
	}
	id, err := d.Profile.id()
	d.ProfileID = id
	return d, err
}

func (d Decision) validate(ev *ledger.Event, schedule string) error {
	p := d.Profile
	evidence, err := model.EvidenceFor(ev)
	if err != nil {
		return err
	}
	want, rating := policy(ev, schedule, evidence)
	if p.Policy != want || d.Rating != rating {
		return fmt.Errorf("unexpected scheduler policy %q or rating %d", p.Policy, d.Rating)
	}
	id, err := p.id()
	if err != nil || id != d.ProfileID {
		return errors.New("scheduler profile checksum mismatch")
	}
	if (d.DueMS != nil) != (want == "srs/v1" || want == "daily/v1") {
		return errors.New("invalid scheduler due date")
	}
	if want == "daily/v1" && p.Zone == "" {
		return errors.New("missing daily time zone")
	}
	if want == "srs/v1" {
		if p.Implementation != implementation {
			return fmt.Errorf("unsupported scheduler %q", p.Implementation)
		}
		if p.Parameters == nil || p.Parameters.EnableFuzz {
			return errors.New("missing or nondeterministic FSRS parameters")
		}
	}
	return nil
}

// Recompute from the surviving predecessor, not the old due date. In
// particular, voiding the previous review can make this the first review.
func (d Decision) next(x ledger.Execer, ev *ledger.Event) (gofsrs.Card, error) {
	c, err := load(x, ev.CardID)
	if err != nil {
		return c, err
	}
	f := gofsrs.NewFSRS(*d.Profile.Parameters)
	return f.Next(c, ev.Time().UTC(), d.Rating).Card, nil
}
