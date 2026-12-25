package model

import (
	"errors"

	"github.com/kylegrover/boredroom/core/ledger"
)

// Evidence records the conditions of a card outcome. Only independent
// checks contribute to tested accuracy, Elo and SRS under policy 1.
type Evidence struct {
	Version      int    `json:"version"`
	Kind         string `json:"kind"`
	Format       string `json:"format"`
	Options      int    `json:"options"`
	Purpose      string `json:"purpose"`
	Assistance   string `json:"assistance"`
	Method       string `json:"method"`
	JudgeModel   string `json:"judge_model,omitempty"`
	JudgeVerdict string `json:"judge_verdict,omitempty"`
}

func EvidenceFor(ev *ledger.Event) (Evidence, error) {
	var data struct {
		Evidence Evidence `json:"evidence"`
	}
	if err := ev.DataInto(&data); err != nil {
		return Evidence{}, err
	}
	d := data.Evidence
	if d.Version != 1 || d.Format == "" || d.Purpose == "" || d.Assistance == "" || d.Method == "" || d.Options < 0 {
		return d, errors.New("missing or unsupported observation conditions")
	}
	switch d.Kind {
	case "independent":
		if ev.Verb != ledger.Answered || ev.Correct == nil || d.Assistance != "none" || d.Purpose == "practice" || d.Purpose == "early" || d.Purpose == "detour" || d.Purpose == "learn" || d.Purpose == "recall" {
			return d, errors.New("invalid independent check")
		}
	case "self_report", "exposure", "engagement", "practice", "external":
	default:
		return d, errors.New("unsupported evidence kind")
	}
	return d, nil
}
