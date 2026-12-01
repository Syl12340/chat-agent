package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Voice bridging connects chat audio to a speech model. Nothing here generates or
// understands speech itself: a local Whisper or an Edge-TTS sidecar does, and this
// type is only the boundary that keeps that call small, bounded and inspectable.
// Bundling the models would put hundreds of megabytes and a set of picky native
// dependencies into the core, which this deployment is not built for.

var (
	// ErrVoiceDisabled means no speech service is configured.
	ErrVoiceDisabled = errors.New("voice bridge is not configured")
	// ErrVoiceRejected means the service answered but refused the request.
	ErrVoiceRejected = errors.New("voice service rejected the request")
)

// VoiceConfig describes where the speech services live. An empty URL disables that
// direction independently: a deployment may want to transcribe without speaking.
type VoiceConfig struct {
	ASRURL string
	TTSURL string
	// Token is sent as a bearer credential to both services.
	Token string
	// Timeout bounds one call. Speech models are slower than chat completions, so
	// this is separate from the HTTP client defaults.
	Timeout time.Duration
	// MaxBytes bounds the response, since a TTS service returning a long stream
	// would otherwise fill memory.
	MaxBytes int64
	// MaxText bounds the text sent for synthesis.
	MaxText int
}

// VoiceBridge calls the configured speech services.
type VoiceBridge struct {
	config VoiceConfig
	client *http.Client
}

// NewVoiceBridge validates the endpoints and returns a bridge. A bridge with no
// endpoints is usable and simply reports itself disabled.
func NewVoiceBridge(cfg VoiceConfig) (*VoiceBridge, error) {
	for _, endpoint := range []string{cfg.ASRURL, cfg.TTSURL} {
		if endpoint == "" {
			continue
		}
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Host == "" {
			return nil, errors.New("invalid voice service URL")
		}
		if parsed.Scheme != "https" && !(parsed.Scheme == "http" && loopbackURL(parsed)) {
			// Plain HTTP is allowed only to a service on this machine. Shipping
			// audio or transcripts over the open network in the clear is not a
			// trade worth making for convenience.
			return nil, errors.New("voice service must be HTTPS or loopback HTTP")
		}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 8 << 20
	}
	if cfg.MaxText <= 0 {
		cfg.MaxText = 500
	}
	return &VoiceBridge{config: cfg, client: &http.Client{Timeout: cfg.Timeout}}, nil
}

func loopbackURL(parsed *url.URL) bool {
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// CanTranscribe and CanSynthesize report which directions are configured, so a
// channel can advertise only the abilities it actually has.
func (v *VoiceBridge) CanTranscribe() bool { return v != nil && v.config.ASRURL != "" }
func (v *VoiceBridge) CanSynthesize() bool { return v != nil && v.config.TTSURL != "" }

// Transcribe sends audio to the speech service and returns the text it heard.
func (v *VoiceBridge) Transcribe(ctx context.Context, audio []byte, filename string) (string, error) {
	if !v.CanTranscribe() {
		return "", ErrVoiceDisabled
	}
	if len(audio) == 0 || int64(len(audio)) > v.config.MaxBytes {
		return "", ErrVoiceRejected
	}
	if filename == "" {
		filename = "voice.amr"
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(audio); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.config.ASRURL, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if v.config.Token != "" {
		req.Header.Set("Authorization", "Bearer "+v.config.Token)
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, v.config.MaxBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", ErrVoiceRejected
	}
	var result struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", errors.New("invalid speech response")
	}
	text := strings.TrimSpace(result.Text)
	if text == "" {
		return "", ErrVoiceRejected
	}
	return text, nil
}

// Synthesize turns text into audio the messaging client can play.
func (v *VoiceBridge) Synthesize(ctx context.Context, text string) ([]byte, error) {
	if !v.CanSynthesize() {
		return nil, ErrVoiceDisabled
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || len([]rune(trimmed)) > v.config.MaxText {
		return nil, ErrVoiceRejected
	}
	payload, err := json.Marshal(map[string]string{"text": trimmed})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.config.TTSURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if v.config.Token != "" {
		req.Header.Set("Authorization", "Bearer "+v.config.Token)
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrVoiceRejected
	}
	audio, err := io.ReadAll(io.LimitReader(resp.Body, v.config.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(audio)) > v.config.MaxBytes {
		return nil, ErrVoiceRejected
	}
	if len(audio) == 0 {
		return nil, ErrVoiceRejected
	}
	return audio, nil
}
