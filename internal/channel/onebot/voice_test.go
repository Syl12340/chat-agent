package onebot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSendVoiceFilePostsRecordSegment(t *testing.T) {
	var got struct {
		UserID  int64            `json:"user_id"`
		Message []map[string]any `json:"message"`
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/send_private_msg" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0}`))
	}))
	defer ts.Close()
	client, err := NewActionClient(ActionConfig{BaseURL: ts.URL, Token: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "voice.mp3")
	if err := os.WriteFile(path, []byte("mp3"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := client.SendVoiceFile(context.Background(), "private", "20002", path); err != nil {
		t.Fatalf("SendVoiceFile: %v", err)
	}
	if got.UserID != 20002 || len(got.Message) != 1 || got.Message[0]["type"] != "record" {
		t.Fatalf("unexpected payload: %+v / %+v", got.UserID, got.Message)
	}
	data, _ := got.Message[0]["data"].(map[string]any)
	file, _ := data["file"].(string)
	if !strings.HasPrefix(file, "file://") || !strings.HasSuffix(file, "voice.mp3") {
		t.Fatalf("record file = %q", file)
	}
	if err := client.SendVoiceFile(context.Background(), "private", "20002", "voice.mp3"); err == nil {
		t.Fatal("relative voice path accepted")
	}
}
