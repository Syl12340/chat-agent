package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
)

func TestAsyncToolStatusAndJobReferences(t *testing.T) {
	imageID := strings.Repeat("a", 32)
	cases := []struct {
		name, output, status, kind, job string
	}{
		{"image_generate", `{"job_id":"` + imageID + `","status":"running"}`, "background", "image", imageID},
		{"image_status", `{"job_id":"` + imageID + `","status":"completed","image_id":"img_1"}`, "completed", "image", imageID},
		{"image_status", `{"job_id":"` + imageID + `","status":"unknown"}`, "unfinished", "image", imageID},
		{"image_edit", `{"job_id":"` + imageID + `","status":"running"}`, "background", "image", imageID},
		{"local_job_start", `{"operation_id":"op_abc","status":"queued"}`, "background", "local_job", "op_abc"},
		{"local_job_status", `{"operation_id":"op_abc","status":"completed"}`, "completed", "local_job", "op_abc"},
		{"workspace_shell", `{"operation_id":"abc","status":"queued"}`, "background", "", ""},
		{"workspace_shell", `{"operation_id":"abc","status":"timed_out"}`, "unfinished", "", ""},
	}
	for _, c := range cases {
		tool := turns.ToolEvent{ID: "call", Name: c.name, Status: "running"}
		finishToolView(&tool, &probe.ToolResult{Output: c.output}, time.Second)
		if tool.Status != c.status {
			t.Errorf("%s %q: status=%q, want %q", c.name, c.output, tool.Status, c.status)
		}
		if tool.JobKind != c.kind || tool.JobID != c.job {
			t.Errorf("%s: job ref=(%q,%q), want (%q,%q)", c.name, tool.JobKind, tool.JobID, c.kind, c.job)
		}
		if c.name == "local_job_start" && tool.OperationID != "op_abc" {
			t.Errorf("local_job_start kept no operation id for the drawer: %q", tool.OperationID)
		}
	}
}

type imagePoll113Stub struct {
	polls int
	id    string
}

func (p *imagePoll113Stub) Stream(_ context.Context, r probe.ModelRequest, _ func(probe.Event)) (probe.Message, error) {
	p.polls++
	if p.polls <= 3 && r.HostStep.ToolsAllowed {
		call := probe.ToolCall{ID: fmt.Sprintf("req-%d", p.polls), Type: "function", Function: probe.FunctionCall{
			Name: "image_status", Arguments: fmt.Sprintf(`{"job_id":"%s"}`, p.id)}}
		return probe.Message{Role: "assistant", ToolCalls: []probe.ToolCall{call}}, nil
	}
	return probe.Message{Role: "assistant", Content: "end of controlled observation"}, nil
}

// Review 0.7.113 P1-4: image_status repeated the same running answer on every
// model request because its executor called lookupImageJob directly. It must
// go through AwaitReceipt so the host parks the turn, like other job statuses.
func TestImageStatusUsesHostWait(t *testing.T) {
	s := qqTestServer(t)
	session := "study"
	id := strings.Repeat("a", 32)
	s.activeImageJob = imageWork{session: session, id: id}
	if err := s.saveImageJob(session, imageJobRecord{imageJob: imageJob{ID: id, Status: "running"}, RequestDigest: strings.Repeat("1", 64), RoleID: "companion"}); err != nil {
		t.Fatal(err)
	}
	provider := &imagePoll113Stub{id: id}
	cfg := probe.DefaultConfig()
	cfg.Model = "fixture"
	cfg.Provider = provider
	cfg.DisableBuiltinClock = true
	cfg.ContinuousRun = true
	cfg.Timeout = 4 * time.Second
	cfg.Tools = s.imageControlTools(session)[:1]
	parked := 0
	cfg.ParkReceipt = func(context.Context, probe.Checkpoint, func(context.Context) error) error {
		parked++
		return nil
	}
	sess := probe.NewSession()
	a, err := probe.New(cfg, sess)
	if err != nil {
		t.Fatal(err)
	}
	if err := probe.Run(t.Context(), a, cfg.Timeout, "check job", nil); err != nil {
		t.Fatal(err)
	}
	if parked == 0 {
		t.Fatalf("image_status never parked the host: polls=%d", provider.polls)
	}
}
