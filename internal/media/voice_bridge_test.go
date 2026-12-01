package media

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVoiceBridgeWithoutEndpointsIsDisabled(t *testing.T) {
	bridge, err := NewVoiceBridge(VoiceConfig{})
	if err != nil {
		t.Fatalf("an empty config must build: %v", err)
	}
	if bridge.CanTranscribe() || bridge.CanSynthesize() {
		t.Fatal("nothing configured, nothing advertised")
	}
	if _, err := bridge.Transcribe(context.Background(), []byte("x"), "a.amr"); !errors.Is(err, ErrVoiceDisabled) {
		t.Fatalf("transcribe error = %v", err)
	}
	if _, err := bridge.Synthesize(context.Background(), "你好"); !errors.Is(err, ErrVoiceDisabled) {
		t.Fatalf("synthesize error = %v", err)
	}
}

func TestVoiceBridgeRejectsPlainRemoteHTTP(t *testing.T) {
	if _, err := NewVoiceBridge(VoiceConfig{ASRURL: "http://speech.example.com/asr"}); err == nil {
		t.Fatal("audio should not travel in the clear to a remote host")
	}
	// Loopback over HTTP is how a local sidecar is normally reachable.
	if _, err := NewVoiceBridge(VoiceConfig{ASRURL: "http://127.0.0.1:9000/asr"}); err != nil {
		t.Fatalf("loopback http rejected: %v", err)
	}
}

func TestVoiceBridgeTranscribes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if _, _, err := r.FormFile("file"); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "  今天下午面试加油  "})
	}))
	defer server.Close()
	bridge, err := NewVoiceBridge(VoiceConfig{ASRURL: server.URL, Token: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	text, err := bridge.Transcribe(context.Background(), []byte("AUDIO"), "voice.amr")
	if err != nil {
		t.Fatalf("transcribe: %v", err)
	}
	if text != "今天下午面试加油" {
		t.Fatalf("text = %q", text)
	}
}

func TestVoiceBridgeTranscribeRejectsEmptyTranscript(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"text":"   "}`)
	}))
	defer server.Close()
	bridge, _ := NewVoiceBridge(VoiceConfig{ASRURL: server.URL})
	if _, err := bridge.Transcribe(context.Background(), []byte("AUDIO"), ""); !errors.Is(err, ErrVoiceRejected) {
		t.Fatalf("error = %v, want rejected", err)
	}
}

func TestVoiceBridgeSynthesizes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if payload.Text != "在的" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte("AUDIOBYTES"))
	}))
	defer server.Close()
	bridge, err := NewVoiceBridge(VoiceConfig{TTSURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	audio, err := bridge.Synthesize(context.Background(), "在的")
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	if string(audio) != "AUDIOBYTES" {
		t.Fatalf("audio = %q", audio)
	}
}

func TestVoiceBridgeSynthesizeBoundsTextAndAudio(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("A", 4096))
	}))
	defer server.Close()
	bridge, _ := NewVoiceBridge(VoiceConfig{TTSURL: server.URL, MaxBytes: 1024, MaxText: 4})
	if _, err := bridge.Synthesize(context.Background(), "这句话超过四个字了"); !errors.Is(err, ErrVoiceRejected) {
		t.Fatalf("long text error = %v", err)
	}
	if _, err := bridge.Synthesize(context.Background(), "在的"); !errors.Is(err, ErrVoiceRejected) {
		t.Fatalf("oversized audio error = %v", err)
	}
}

func TestVoiceBridgeRejectsFailedService(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	bridge, _ := NewVoiceBridge(VoiceConfig{ASRURL: server.URL, TTSURL: server.URL})
	if _, err := bridge.Transcribe(context.Background(), []byte("AUDIO"), "a.amr"); !errors.Is(err, ErrVoiceRejected) {
		t.Fatalf("transcribe error = %v", err)
	}
	if _, err := bridge.Synthesize(context.Background(), "在的"); !errors.Is(err, ErrVoiceRejected) {
		t.Fatalf("synthesize error = %v", err)
	}
}
