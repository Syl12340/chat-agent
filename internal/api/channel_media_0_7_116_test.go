package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	channelstore "chat-agent/internal/channel"
)

// voiceRecordingSender extends the pacing fake with the optional record sink.
type voiceRecordingSender struct {
	recordingSender
	voicePaths []string
	voiceData  [][]byte
	ttsBodies  []string
}

func (v *voiceRecordingSender) SendVoiceFile(_ context.Context, _, _, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	v.voicePaths = append(v.voicePaths, path)
	v.voiceData = append(v.voiceData, data)
	return nil
}

// A [voice:…] segment becomes a synthesis request followed by one record
// segment inside the same paced delivery, so counts and interruption rules do
// not change: it is still one bubble.
func TestOneBotVoiceBubbleSynthesizesAndSendsRecord(t *testing.T) {
	s := qqTestServer(t)
	tts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/speech" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if input, _ := body["input"].(string); input != "嗯嗯" {
			http.Error(w, "unexpected input", 400)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3fake-mp3"))
	}))
	defer tts.Close()
	s.config.Agent.Demo = false
	s.config.Agent.BaseURL = tts.URL
	s.config.Agent.APIKey = "test-key"
	s.config.Speech.Model = "tts-test"
	s.config.Speech.Voice = "female_sweet"

	sender := &voiceRecordingSender{}
	o := newPacingTestIntegration(sender)
	o.server = s
	bionic, err := channelstore.OpenBionicSettings(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	o.bionic = bionic

	record := outboxRecord("你好[voice:嗯嗯]")
	bubble := channelstore.Bubble{Segments: []channelstore.Segment{{Type: channelstore.SegAudio, Caption: "嗯嗯"}}}
	if err := o.sendBubble(record, bubble, false); err != nil {
		t.Fatalf("voice bubble failed: %v", err)
	}
	if len(sender.voicePaths) != 1 || len(sender.voiceData) != 1 {
		t.Fatalf("voice record sends = %d, want 1 (texts: %v)", len(sender.voicePaths), sender.snapshot())
	}
	if string(sender.voiceData[0]) != "ID3fake-mp3" {
		t.Fatalf("voice bytes = %q", sender.voiceData[0])
	}
	if !strings.HasSuffix(sender.voicePaths[0], ".mp3") {
		t.Fatalf("voice file path = %q", sender.voicePaths[0])
	}
	if _, err := os.Stat(sender.voicePaths[0]); !os.IsNotExist(err) {
		t.Fatalf("temp voice file was not cleaned up: %v", err)
	}
}

// Without speech configured the voice bubble is skipped rather than turning a
// normal reply into an unknown partial delivery.
func TestOneBotVoiceBubbleSkippedWhenSpeechUnavailable(t *testing.T) {
	s := qqTestServer(t)
	if s.speechEnabled() {
		t.Skip("fixture unexpectedly has speech enabled")
	}
	sender := &voiceRecordingSender{}
	o := newPacingTestIntegration(sender)
	o.server = s
	bionic, err := channelstore.OpenBionicSettings(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	o.bionic = bionic
	record := outboxRecord("你好[voice:嗯嗯]")
	bubble := channelstore.Bubble{Segments: []channelstore.Segment{{Type: channelstore.SegAudio, Caption: "嗯嗯"}}}
	if err := o.sendBubble(record, bubble, false); err != nil {
		t.Fatalf("voice bubble with speech unavailable should be skipped, got %v", err)
	}
	if len(sender.voicePaths) != 0 {
		t.Fatalf("voice sent without speech configured: %v", sender.voicePaths)
	}
}
