package channel

import (
	"context"
	"strings"
	"unicode"
)

// Group attention: a character sitting in a group should mostly listen. Talking on
// every message is what makes a bot feel like a bot, and paying the main model to
// read ten lines of other people's small talk is the fastest way to burn a budget.
// The gate answers one question — does this message deserve a reaction — and it
// answers it as cheaply as it can.

// GateAction is what the gate decided to do with a message.
type GateAction string

const (
	// ActionIgnore leaves the message unanswered.
	ActionIgnore GateAction = "ignore"
	// ActionReact puts an emoji on the message instead of replying: the cheapest
	// way to show the character was there without interrupting anyone.
	ActionReact GateAction = "react"
	// ActionReply lets the message reach the model.
	ActionReply GateAction = "reply"
)

// Attention is everything the gate is allowed to consider. Deliberately small: a
// gate that needs the whole conversation is just the model again.
type Attention struct {
	// Scope is "private" or "group".
	Scope string
	// Addressed means the message names the bot, by at-mention or by quoting one
	// of its messages.
	Addressed bool
	// InCooldown means the character answered in this chat moments ago.
	InCooldown bool
	// Recent contains bounded, untrusted context from the same group only.
	Recent []string
	// Text is the readable text of the message.
	Text string
}

// GateDecision is the gate's answer.
type GateDecision struct {
	Action     GateAction
	EmojiID    string
	Confidence float64
	Reason     string
}

// AttentionScorer judges whether a message is worth answering. It stands in for the
// light model in the scheme: a caller without one simply never gets a reply the
// rules did not already allow.
type AttentionScorer interface {
	Score(ctx context.Context, attention Attention) (float64, error)
}

// GatePolicy holds the thresholds. They are values rather than constants because
// how talkative a character should be is a per-deployment taste.
type GatePolicy struct {
	// ReplyThreshold is the confidence a scorer must reach before the model runs.
	ReplyThreshold float64
	// ReactChance is how often a low-value message gets an emoji instead of silence.
	ReactChance float64
}

// DefaultGatePolicy matches the scheme: 0.72 confidence, 5% reactions.
func DefaultGatePolicy() GatePolicy {
	return GatePolicy{ReplyThreshold: 0.72, ReactChance: 0.05}
}

// ReplyGate decides whether a message deserves an answer.
type ReplyGate struct {
	Policy GatePolicy
	Scorer AttentionScorer
	// roll returns a value in [0,1). Nil means reactions never fire, which is what
	// a test wants and what keeps behaviour deterministic when nobody set it up.
	roll func() float64
}

// NewReplyGate builds a gate. A nil scorer leaves only the rules in force.
func NewReplyGate(policy GatePolicy, scorer AttentionScorer, roll func() float64) *ReplyGate {
	if policy.ReplyThreshold <= 0 || policy.ReplyThreshold > 1 {
		policy.ReplyThreshold = 0.72
	}
	if policy.ReactChance < 0 || policy.ReactChance > 1 {
		policy.ReactChance = 0.05
	}
	return &ReplyGate{Policy: policy, Scorer: scorer, roll: roll}
}

// Decide returns what to do with one message.
func (g *ReplyGate) Decide(ctx context.Context, attention Attention) GateDecision {
	// A private message is a message to this character; there is no room to intrude.
	if attention.Scope != "group" {
		return GateDecision{Action: ActionReply, Confidence: 1, Reason: "direct message"}
	}
	if attention.Addressed {
		return GateDecision{Action: ActionReply, Confidence: 1, Reason: "addressed"}
	}
	if attention.InCooldown {
		// Answering twice in a row reads as piling on, even when both messages
		// were fair to answer.
		return GateDecision{Action: ActionIgnore, Reason: "answered recently"}
	}
	if isLowValueText(attention.Text) {
		if g.roll != nil && g.roll() < g.Policy.ReactChance {
			return GateDecision{Action: ActionReact, Confidence: 1, Reason: "cheap acknowledgement"}
		}
		return GateDecision{Action: ActionIgnore, Reason: "nothing to answer"}
	}
	if g.Scorer == nil {
		// No way to judge, so do not guess. Silence in a group costs nothing;
		// talking at the wrong moment costs the character's credibility.
		return GateDecision{Action: ActionIgnore, Reason: "no attention scorer"}
	}
	confidence, err := g.Scorer.Score(ctx, attention)
	if err != nil {
		return GateDecision{Action: ActionIgnore, Reason: "scorer unavailable"}
	}
	if confidence < g.Policy.ReplyThreshold {
		return GateDecision{Action: ActionIgnore, Confidence: confidence, Reason: "below threshold"}
	}
	return GateDecision{Action: ActionReply, Confidence: confidence, Reason: "scorer judgement"}
}

// isLowValueText reports whether a message carries too little to answer: a bare
// acknowledgement, a laugh, an emoji, or a repeated character. These are the
// messages people send to each other, not to a character.
func isLowValueText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	runes := []rune(trimmed)
	meaningful := 0
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			meaningful++
		}
	}
	if meaningful == 0 {
		return true
	}
	if meaningful <= 3 {
		return true
	}
	// A short message of one repeated character ("哈哈哈哈", "啊啊啊啊") is a laugh,
	// not a contribution.
	if meaningful <= 6 {
		first := rune(0)
		repeated := true
		for _, r := range runes {
			if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
				continue
			}
			if first == 0 {
				first = r
				continue
			}
			if r != first {
				repeated = false
				break
			}
		}
		if repeated {
			return true
		}
	}
	return false
}
