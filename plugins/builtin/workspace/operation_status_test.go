package workspace

import (
	"context"
	"encoding/json"
	"testing"
)

func TestOperationStatusKeepsReceiptInOriginalSession(t *testing.T) {
	plugin := &Plugin{jobs: shellJobs{dir: t.TempDir()}}
	if err := plugin.jobs.save("job_one", shellRecord{Session: "session_one", Result: shellResult{Status: "succeeded", Stdout: "saved output"}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ session, status, output string }{
		{"session_one", "succeeded", "saved output"},
		{"session_two", "outcome_unknown", ""},
	} {
		raw, err := plugin.OperationStatus(context.Background(), tc.session, "workspace_shell", "job_one")
		var result shellResult
		if err != nil || json.Unmarshal(raw, &result) != nil || result.Status != tc.status || result.Stdout != tc.output {
			t.Fatalf("session %s got status %q, output %q, error %v", tc.session, result.Status, result.Stdout, err)
		}
	}
}
