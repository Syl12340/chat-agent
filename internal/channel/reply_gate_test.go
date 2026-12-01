package channel

import (
	"context"
	"errors"
	"testing"
)

type fixedScorer struct {
	confidence float64
	err        error
	calls      int
}

func (f *fixedScorer) Score(context.Context, Attention) (float64, error) {
	f.calls++
	return f.confidence, f.err
}

func decide(t *testing.T, gate *ReplyGate, attention Attention) GateDecision {
	t.Helper()
	return gate.Decide(context.Background(), attention)
}

func TestGateAlwaysAnswersDirectMessages(t *testing.T) {
	gate := NewReplyGate(DefaultGatePolicy(), nil, nil)
	decision := decide(t, gate, Attention{Scope: "private", Text: "在吗"})
	if decision.Action != ActionReply {
		t.Fatalf("private message action = %q, want reply", decision.Action)
	}
}

func TestGateAnswersWhenAddressedEvenInCooldown(t *testing.T) {
	gate := NewReplyGate(DefaultGatePolicy(), nil, nil)
	decision := decide(t, gate, Attention{Scope: "group", Addressed: true, InCooldown: true, Text: "你怎么看"})
	if decision.Action != ActionReply {
		t.Fatalf("addressed action = %q, want reply", decision.Action)
	}
}

func TestGateStaysQuietInCooldown(t *testing.T) {
	gate := NewReplyGate(DefaultGatePolicy(), &fixedScorer{confidence: 0.99}, nil)
	decision := decide(t, gate, Attention{Scope: "group", InCooldown: true, Text: "这个方案我觉得还行"})
	if decision.Action != ActionIgnore {
		t.Fatalf("cooldown action = %q, want ignore", decision.Action)
	}
}

func TestGateIgnoresAcknowledgementsWithoutAskingTheModel(t *testing.T) {
	scorer := &fixedScorer{confidence: 0.99}
	gate := NewReplyGate(DefaultGatePolicy(), scorer, func() float64 { return 0.9 })
	for _, text := range []string{"草", "哈哈哈", "好的", "666", "？", "啊啊啊啊"} {
		decision := decide(t, gate, Attention{Scope: "group", Text: text})
		if decision.Action != ActionIgnore {
			t.Errorf("%q action = %q, want ignore", text, decision.Action)
		}
	}
	if scorer.calls != 0 {
		t.Fatalf("scorer was called %d times for messages the rules already settled", scorer.calls)
	}
}

func TestGateSometimesReactsToAcknowledgements(t *testing.T) {
	gate := NewReplyGate(DefaultGatePolicy(), nil, func() float64 { return 0.0 })
	if decision := decide(t, gate, Attention{Scope: "group", Text: "草"}); decision.Action != ActionReact {
		t.Fatalf("action = %q, want react when the roll passes", decision.Action)
	}
}

func TestGateNeverReactsInADirectMessage(t *testing.T) {
	gate := NewReplyGate(DefaultGatePolicy(), nil, func() float64 { return 0.0 })
	if decision := decide(t, gate, Attention{Scope: "private", Text: "草"}); decision.Action != ActionReply {
		t.Fatalf("private acknowledgement action = %q, want reply", decision.Action)
	}
}

func TestGateIgnoresWithoutAScorer(t *testing.T) {
	gate := NewReplyGate(DefaultGatePolicy(), nil, nil)
	decision := decide(t, gate, Attention{Scope: "group", Text: "今天下午那场比赛你们看了吗"})
	if decision.Action != ActionIgnore {
		t.Fatalf("action = %q, want ignore when nothing can judge", decision.Action)
	}
}

func TestGateUsesScorerAboveThreshold(t *testing.T) {
	scorer := &fixedScorer{confidence: 0.8}
	gate := NewReplyGate(DefaultGatePolicy(), scorer, nil)
	decision := decide(t, gate, Attention{Scope: "group", Text: "今天下午那场比赛你们看了吗"})
	if decision.Action != ActionReply || decision.Confidence != 0.8 {
		t.Fatalf("decision = %+v", decision)
	}
	if scorer.calls != 1 {
		t.Fatalf("scorer calls = %d", scorer.calls)
	}
}

func TestGateHoldsBelowThreshold(t *testing.T) {
	gate := NewReplyGate(DefaultGatePolicy(), &fixedScorer{confidence: 0.5}, nil)
	if decision := decide(t, gate, Attention{Scope: "group", Text: "今天下午那场比赛你们看了吗"}); decision.Action != ActionIgnore {
		t.Fatalf("action = %q, want ignore below threshold", decision.Action)
	}
}

func TestGateHoldsWhenScorerFails(t *testing.T) {
	gate := NewReplyGate(DefaultGatePolicy(), &fixedScorer{err: errors.New("offline")}, nil)
	if decision := decide(t, gate, Attention{Scope: "group", Text: "今天下午那场比赛你们看了吗"}); decision.Action != ActionIgnore {
		t.Fatalf("action = %q, want ignore when the scorer fails", decision.Action)
	}
}

func TestNewReplyGateRepairsImpossiblePolicy(t *testing.T) {
	gate := NewReplyGate(GatePolicy{ReplyThreshold: 3, ReactChance: -1}, nil, nil)
	if gate.Policy.ReplyThreshold != 0.72 || gate.Policy.ReactChance != 0.05 {
		t.Fatalf("policy = %+v", gate.Policy)
	}
}
