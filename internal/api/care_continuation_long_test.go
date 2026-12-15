package api

import (
	"fmt"
	"testing"
	"time"

	"chat-agent/internal/probe"
)

// A long turn can collect more supplements than the 32-turn display window shows. With
// 32 supplements the batch root fell out of turns.List, so selecting the continuation
// source found neither the root nor its range and blocked a legitimate invitation.
func TestChatContinuationSourceSurvivesLongSupplementBatch(t *testing.T) {
	for _, n := range []int{31, 32} {
		t.Run(fmt.Sprintf("%d supplements", n), func(t *testing.T) {
			s, id, _, release := supplementFixture(t)
			session, err := s.session(id)
			if err != nil {
				t.Fatal(err)
			}
			cfg := probe.DefaultConfig()
			cfg.Demo, cfg.SessionID = true, id
			if _, _, err := s.turns.Enqueue(id, "base", "计划复习数学", "auto"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.turns.Begin(id, 0, nil); err != nil {
				t.Fatal(err)
			}
			a, err := probe.New(cfg, session)
			if err != nil {
				t.Fatal(err)
			}
			if err := probe.Run(t.Context(), a, cfg.Timeout, "计划复习数学", nil); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < n; i++ {
				rid := fmt.Sprintf("note_%d", i)
				text := fmt.Sprintf("再看第%d题", i)
				if i == n-1 {
					text = "数学分析这件事晚点再聊吧"
				}
				if _, _, err := s.turns.Enqueue(id, rid, text, "auto"); err != nil {
					t.Fatal(err)
				}
				if _, err := s.turns.MarkSupplement(id, rid); err != nil {
					t.Fatal(err)
				}
				if i%4 == 0 {
					if a, err = probe.New(cfg, session); err != nil {
						t.Fatal(err)
					}
				}
				if !a.AddSupplement(rid, text) {
					t.Fatal("supplement was not accepted")
				}
				if i%4 == 3 || i == n-1 {
					if err := a.FlushSupplements(); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := s.turns.Finish(id, "base", "completed", "好", "", len(session.Messages()), nil); err != nil {
				t.Fatal(err)
			}
			release()
			message, subject, err := s.chatContinuationSource(id, session, time.Now().Add(time.Hour))
			if err != nil || message == "" || subject == "" {
				t.Fatalf("continuation source after %d supplements: message=%q subject=%q err=%v", n, message, subject, err)
			}
		})
	}
}
