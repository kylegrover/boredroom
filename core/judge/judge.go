// Package judge decides whether a typed answer that fuzzy matching rejected
// is still right: another name for the same thing, a spelling the answer
// list missed. It is optional; with no API key the engine never calls it.
package judge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Question is one answer to judge.
type Question struct {
	Prompt   string   // what the card asked, as text
	Expected []string // accepted answers
	Given    string   // what the learner typed
	Model    string   // model id; empty uses DefaultModel
}

// Judge says yes or no to an answer.
type Judge interface {
	Accepts(ctx context.Context, q Question) (bool, error)
}

// DefaultModel is a small, cheap model: one short yes or no per call.
const DefaultModel = "claude-haiku-5-5"

// MaxGiven is the longest answer sent to a judge.
const MaxGiven = 80

// Anthropic judges with the Claude API.
type Anthropic struct {
	client anthropic.Client
	mu     sync.Mutex
	cache  map[string]bool
}

// NewAnthropic returns a judge that uses the given API key.
func NewAnthropic(apiKey string) *Anthropic {
	return &Anthropic{client: anthropic.NewClient(option.WithAPIKey(apiKey)), cache: map[string]bool{}}
}

// Accepts asks the model whether the answer should count.
func (a *Anthropic) Accepts(ctx context.Context, q Question) (bool, error) {
	given := strings.TrimSpace(q.Given)
	if given == "" || utf8.RuneCountInString(given) > MaxGiven || len(q.Expected) == 0 {
		return false, nil
	}
	model := q.Model
	if model == "" {
		model = DefaultModel
	}
	key := model + "\x00" + strings.ToLower(given) + "\x00" + strings.Join(q.Expected, "|")
	a.mu.Lock()
	v, ok := a.cache[key]
	a.mu.Unlock()
	if ok {
		return v, nil
	}
	msg, err := a.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: 16,
		Thinking:  anthropic.ThinkingConfigParamUnion{OfDisabled: &anthropic.ThinkingConfigDisabledParam{}},
		System:    []anthropic.TextBlockParam{{Text: systemPrompt}},
		Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(Prompt(q)))},
	})
	if err != nil {
		return false, err
	}
	if msg.StopReason == "refusal" {
		return false, errors.New("the judge declined to answer")
	}
	var text string
	for _, block := range msg.Content {
		if t, ok := block.AsAny().(anthropic.TextBlock); ok {
			text += t.Text
		}
	}
	verdict, err := Parse(text)
	if err != nil {
		return false, err
	}
	a.mu.Lock()
	a.cache[key] = verdict
	a.mu.Unlock()
	return verdict, nil
}

const systemPrompt = `You grade one answer on a flashcard. Reply with exactly one word: yes or no.
Say yes when the learner's answer names the same thing as an accepted answer: another
common name, a short or official form, a translation, or a spelling with typos. Say no
when it names something else, is too vague, or only partly matches.`

// Prompt is the user message for a question.
func Prompt(q Question) string {
	var b strings.Builder
	if q.Prompt != "" {
		fmt.Fprintf(&b, "Card: %s\n", q.Prompt)
	}
	fmt.Fprintf(&b, "Accepted answers: %s\n", strings.Join(q.Expected, "; "))
	fmt.Fprintf(&b, "Learner's answer: %s\n", strings.TrimSpace(q.Given))
	b.WriteString("Typos are allowed. Is the learner's answer correct? Reply yes or no.")
	return b.String()
}

// Parse reads a yes or no reply.
func Parse(reply string) (bool, error) {
	w := strings.ToLower(strings.Trim(strings.TrimSpace(reply), ".!\"' "))
	switch {
	case strings.HasPrefix(w, "yes"):
		return true, nil
	case strings.HasPrefix(w, "no"):
		return false, nil
	}
	return false, fmt.Errorf("judge gave no verdict: %q", reply)
}
