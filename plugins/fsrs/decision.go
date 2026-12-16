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

// ID is the checksum stored with each decision.
func (p Profile) ID() (string, error) {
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

// Policy versions cover event eligibility and the rating mapping, separately
// from the version of the FSRS implementation. New decisions use current;
// replay checks each event against the version it recorded, so old reviews
// keep their exact meaning.
//
//   - srs/v1: a correct answer is Good, a wrong one Again, in any format.
//   - srs/v2: a correct pick from shown options (choice, map) is Hard: a pass
//     with a smaller stability gain, because recognising an answer is weaker
//     evidence than producing it (Rowland 2014). Typed answers stay Good.
const currentSRS = "srs/v2"

func policy(ev *ledger.Event, schedule string, evidence model.Evidence) (string, gofsrs.Rating) {
	return policyFor(currentSRS, ev, schedule, evidence)
}

// IsSRS reports whether a recorded policy is a spaced-repetition review.
func IsSRS(p string) bool { return p == "srs/v1" || p == "srs/v2" }

// SRSPolicies lists every recorded spaced-repetition policy, for queries.
var SRSPolicies = []string{"srs/v1", "srs/v2"}

func policyFor(srs string, ev *ledger.Event, schedule string, evidence model.Evidence) (string, gofsrs.Rating) {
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
		r := ratingFor(ev)
		if r == 0 {
			break
		}
		if srs == "srs/v2" && r > gofsrs.Hard && (evidence.Format == "choice" || evidence.Format == "map") {
			r = gofsrs.Hard
		}
		return srs, r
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
	case "srs/v1", "srs/v2":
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
	id, err := d.Profile.ID()
	d.ProfileID = id
	return d, err
}

func (d Decision) validate(ev *ledger.Event, schedule string) error {
	p := d.Profile
	evidence, err := model.EvidenceFor(ev)
	if err != nil {
		return err
	}
	// Recheck under the SRS version this decision recorded, so a review
	// written under an older policy still validates on replay.
	srs := currentSRS
	if IsSRS(p.Policy) {
		srs = p.Policy
	}
	want, rating := policyFor(srs, ev, schedule, evidence)
	if p.Policy != want || d.Rating != rating {
		return fmt.Errorf("unexpected scheduler policy %q or rating %d", p.Policy, d.Rating)
	}
	id, err := p.ID()
	if err != nil || id != d.ProfileID {
		return errors.New("scheduler profile checksum mismatch")
	}
	if (d.DueMS != nil) != (IsSRS(want) || want == "daily/v1") {
		return errors.New("invalid scheduler due date")
	}
	if want == "daily/v1" && p.Zone == "" {
		return errors.New("missing daily time zone")
	}
	if IsSRS(want) {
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
