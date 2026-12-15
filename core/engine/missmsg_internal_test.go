package engine

import (
	"strings"
	"testing"

	"github.com/kylegrover/boredroom/core/exercise"
)

// A batch miss names the item and its answer, so the learner sees what
// they missed; image-only prompts (flags) still name the answer.
func TestMissMessageNamesItem(t *testing.T) {
	m := missMessage(GameItem{Prompt: exercise.Content{Text: "In Spanish: street"}, Answers: []string{"la calle"}})
	if !strings.Contains(m, "street → la calle") {
		t.Errorf("miss message = %q", m)
	}
	m = missMessage(GameItem{Answers: []string{"San Marino"}})
	if !strings.Contains(m, "“San Marino”") {
		t.Errorf("image-only miss message = %q", m)
	}
}
