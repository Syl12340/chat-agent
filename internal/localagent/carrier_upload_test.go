package localagent

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type uploadTransport func(*http.Request) (*http.Response, error)

func (f uploadTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestArtifactUploadHasIndependentIdleBudget(t *testing.T) {
	carrier := &Carrier{
		BaseURL: "https://fixture.invalid", Device: "fixture", Token: "synthetic",
		Client: &http.Client{Timeout: time.Millisecond},
	}
	artifact := Artifact{Bytes: 7, SHA256: strings.Repeat("a", 64)}
	carrier.Client.Transport = uploadTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return nil, err
		}
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(20 * time.Millisecond):
			return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
		}
	})
	if err := carrier.uploadArtifact(t.Context(), "operation", artifact, strings.NewReader("fixture"), time.Second); err != nil {
		t.Fatal(err)
	}
	carrier.Client.Transport = uploadTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	if err := carrier.uploadArtifact(t.Context(), "operation", artifact, strings.NewReader("fixture"), 20*time.Millisecond); !errors.Is(err, errArtifactIdle) {
		t.Fatalf("stalled upload did not report its idle timeout: %v", err)
	}
}
