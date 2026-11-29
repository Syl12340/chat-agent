package imagegen

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newTestECNU builds a client pointed at a test server, bypassing NewECNU's https
// requirement the same way the other tests here bypass the bridge CLI.
func newTestECNU(t *testing.T, handler http.HandlerFunc) (*ECNU, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &ECNU{
		endpoint: server.URL + "/images/generations",
		key:      "fixture-key",
		model:    "ecnu-image",
		client:   server.Client(),
		maxBytes: ecnuMaxBytes,
	}, server
}

// The endpoint accepts five sizes and rejects everything else, so a request is
// mapped rather than failed - but the mapping has to preserve the shape.
func TestFitSizeKeepsTheShapeAndTheBudget(t *testing.T) {
	cases := []struct{ w, h, wantW, wantH int }{
		{512, 512, 512, 512},
		{1024, 1024, 1024, 1024},
		{1920, 1080, 1280, 720},
		{1080, 1920, 720, 1280},
		{800, 600, 768, 768},
		{300, 300, 512, 512},
		{0, 0, 512, 512},
	}
	for _, test := range cases {
		gotW, gotH := fitSize(test.w, test.h)
		if gotW != test.wantW || gotH != test.wantH {
			t.Fatalf("fitSize(%d,%d) = %dx%d, want %dx%d", test.w, test.h, gotW, gotH, test.wantW, test.wantH)
		}
	}
}

// The endpoint reports a refusal with HTTP 200 and an err_message. Treating that as
// success would hand back an empty result with no explanation.
func TestECNUGenerateReportsARefusalHiddenInA200(t *testing.T) {
	client, _ := newTestECNU(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":1,"data":[{"revised_prompt":"****"}],"err_message":"根据相关法律法规，我们无法提供该内容"}`))
	})
	_, err := client.Generate(context.Background(), Request{Prompt: "测试", Width: 512, Height: 512})
	if err == nil {
		t.Fatal("a 200 carrying err_message must not count as success")
	}
	if !strings.Contains(err.Error(), "无法提供该内容") {
		t.Fatalf("the refusal should reach the caller verbatim, got %v", err)
	}
}

func TestECNUGenerateReturnsTheBytesAndTheirRealSize(t *testing.T) {
	var gotBody map[string]any
	client, _ := newTestECNU(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		payload := map[string]any{
			"created": 1732611704,
			"data":    []map[string]any{{"b64_json": base64.StdEncoding.EncodeToString(pngBytes)}},
		}
		_ = json.NewEncoder(w).Encode(payload)
	})
	result, err := client.Generate(context.Background(), Request{Prompt: "竹林", Width: 1920, Height: 1080})
	if err != nil {
		t.Fatal(err)
	}
	// Base64 is requested on purpose: the URL variant expires after a day.
	if gotBody["response_format"] != "b64_json" {
		t.Fatalf("response_format = %v, want b64_json", gotBody["response_format"])
	}
	if gotBody["size"] != "1280x720" {
		t.Fatalf("size = %v, want the mapped 1280x720", gotBody["size"])
	}
	if len(result.Images) != 1 {
		t.Fatalf("expected one image, got %d", len(result.Images))
	}
	image := result.Images[0]
	if image.MIME != "image/png" {
		t.Fatalf("MIME = %q, want image/png sniffed from the bytes", image.MIME)
	}
	// The size the backend actually used travels with the picture, so a caller
	// cannot mistake a mapped size for the one it asked for.
	if image.Width != 1280 || image.Height != 720 {
		t.Fatalf("reported size = %dx%d, want 1280x720", image.Width, image.Height)
	}
	if !strings.HasSuffix(image.Name, ".png") {
		t.Fatalf("name %q should match the sniffed type", image.Name)
	}
}

func TestECNUGenerateRejectsBadPayloads(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"no data": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"created":1,"data":[]}`))
		},
		"undecodable base64": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"created":1,"data":[{"b64_json":"%%%"}]}`))
		},
		"not an image": func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"created":1,"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString([]byte("plain text")) + `"}]}`))
		},
		"http failure": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	for name, handler := range cases {
		client, _ := newTestECNU(t, handler)
		if _, err := client.Generate(context.Background(), Request{Prompt: "x", Width: 512, Height: 512}); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

func TestECNURejectsOversizedPromptBeforeCalling(t *testing.T) {
	called := false
	client, _ := newTestECNU(t, func(w http.ResponseWriter, r *http.Request) { called = true })
	if _, err := client.Generate(context.Background(), Request{Prompt: strings.Repeat("长", ecnuMaxPrompt+1)}); err == nil {
		t.Fatal("expected a length error")
	}
	if called {
		t.Fatal("an unusable prompt should not reach the network")
	}
}

// ---- fallback ----

type stubGenerator struct {
	profile  string
	healthy  bool
	err      error
	calls    int
	statuses Status
}

func (s *stubGenerator) Enabled() bool          { return true }
func (s *stubGenerator) Profiles() []string     { return []string{s.profile} }
func (s *stubGenerator) DefaultProfile() string { return s.profile }
func (s *stubGenerator) Healthy() bool          { return s.healthy }
func (s *stubGenerator) Reason() string {
	if s.healthy {
		return ""
	}
	return s.profile + " 不可用"
}
func (s *stubGenerator) Status(context.Context) Status { return s.statuses }
func (s *stubGenerator) Generate(context.Context, Request) (*Result, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return &Result{Profile: s.profile, Images: []Image{{Data: pngBytes, MIME: "image/png", Width: 512, Height: 512}}}, nil
}

// The whole point of the pair: an unreachable local renderer must not take the
// capability down while the campus endpoint can still answer.
func TestFallbackUsesTheBackupWhenThePrimaryIsDown(t *testing.T) {
	primary := &stubGenerator{profile: "comfy", healthy: false}
	backup := &stubGenerator{profile: "ecnu-image", healthy: true}
	combined := NewFallback(primary, backup)
	result, err := combined.Generate(context.Background(), Request{Prompt: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Profile != "ecnu-image" {
		t.Fatalf("result came from %q, want the backup", result.Profile)
	}
	if primary.calls != 0 {
		t.Fatal("a backend known to be down should not be called")
	}
	if !combined.Healthy() {
		t.Fatal("one working backend means the capability is available")
	}
}

// A refusal about the request itself will be refused identically elsewhere, so it
// is reported instead of retried on the second backend.
func TestFallbackDoesNotRetryARequestRefusal(t *testing.T) {
	primary := &stubGenerator{profile: "comfy", healthy: true, err: errors.New("提示词被拒绝")}
	backup := &stubGenerator{profile: "ecnu-image", healthy: true}
	combined := NewFallback(primary, backup)
	if _, err := combined.Generate(context.Background(), Request{Prompt: "x"}); err == nil {
		t.Fatal("expected the refusal")
	}
	if backup.calls != 0 {
		t.Fatal("a refusal should not be retried on the second backend")
	}
}

func TestFallbackWithOnlyTheBackendStillWorks(t *testing.T) {
	backup := &stubGenerator{profile: "ecnu-image", healthy: true}
	combined := NewFallback(nil, backup)
	if combined == nil || !combined.Enabled() {
		t.Fatal("a single backend is still a capability")
	}
	result, err := combined.Generate(context.Background(), Request{Prompt: "x"})
	if err != nil || result.Profile != "ecnu-image" {
		t.Fatalf("result = %+v err = %v", result, err)
	}
}

// nil must stay an untyped nil through the interface, or every "is image
// generation configured" check downstream answers yes.
func TestNoBackendIsNoCapability(t *testing.T) {
	if NewFallback(nil, nil) != nil {
		t.Fatal("no backends must yield nil, not a wrapper around nothing")
	}
	if NewECNU(ECNUConfig{}) != nil {
		t.Fatal("an unconfigured endpoint must not exist")
	}
	if NewECNU(ECNUConfig{BaseURL: "https://chat.ecnu.edu.cn/open/api/v1"}) != nil {
		t.Fatal("a missing key must not exist")
	}
	if NewECNU(ECNUConfig{BaseURL: "http://insecure.example", APIKey: "k"}) != nil {
		t.Fatal("a plain-http endpoint must be refused")
	}
}

// A nil *ECNU stored in a Generator is not a nil Generator. Handing one to the
// fallback made it call Profiles() on a nil receiver, which took the whole API
// package down with a panic that looked like a hang. The typed nil has to be
// flattened at the boundary.
func TestFallbackFlattensTypedNils(t *testing.T) {
	var typedNil *ECNU
	if NewFallback(typedNil, nil) != nil {
		t.Fatal("a typed-nil primary and no backup is no capability")
	}
	if NewFallback(nil, typedNil) != nil {
		t.Fatal("a typed-nil backup is no capability")
	}
	working := &stubGenerator{profile: "comfy", healthy: true}
	combined := NewFallback(working, typedNil)
	if combined == nil {
		t.Fatal("a real backend alongside a typed nil is still a capability")
	}
	if profiles := combined.Profiles(); len(profiles) != 1 || profiles[0] != "comfy" {
		t.Fatalf("profiles = %v, want only the real backend", profiles)
	}
	// Calling through must not reach the nil receiver.
	if _, err := combined.Generate(context.Background(), Request{Prompt: "x"}); err != nil {
		t.Fatalf("generate through a real backend: %v", err)
	}
}

func TestECNUEditSendsMultipartAndKeepsTheSourceShape(t *testing.T) {
	var gotField map[string]string
	var gotImageBytes int
	client, server := newTestECNU(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Errorf("edit must be multipart: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		gotField = map[string]string{
			"model":           r.FormValue("model"),
			"prompt":          r.FormValue("prompt"),
			"response_format": r.FormValue("response_format"),
		}
		if file, _, err := r.FormFile("image"); err == nil {
			buf := make([]byte, 4096)
			n, _ := file.Read(buf)
			gotImageBytes = n
			file.Close()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"created":2,"data":[{"b64_json":"` + base64.StdEncoding.EncodeToString(pngBytes) + `"}]}`))
	})
	client.editEndpoint = server.URL + "/images/edits"
	result, err := client.Edit(context.Background(), EditRequest{Image: pngBytes, Prompt: "改成黑色", Width: 768, Height: 768})
	if err != nil {
		t.Fatal(err)
	}
	if gotField["model"] != "ecnu-image" || gotField["prompt"] != "改成黑色" {
		t.Fatalf("multipart fields = %v", gotField)
	}
	// Base64 is requested here too: the URL variant expires.
	if gotField["response_format"] != "b64_json" {
		t.Fatalf("response_format = %q, want b64_json", gotField["response_format"])
	}
	if gotImageBytes == 0 {
		t.Fatal("the source image was not uploaded")
	}
	if len(result.Images) != 1 || result.Images[0].Width != 768 || result.Images[0].Height != 768 {
		t.Fatalf("result = %+v, want the source shape reported", result.Images)
	}
}

func TestECNUEditRejectsANonImageSource(t *testing.T) {
	client, _ := newTestECNU(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("a non-image source should not reach the network")
	})
	if _, err := client.Edit(context.Background(), EditRequest{Image: []byte("plain text"), Prompt: "x"}); err == nil {
		t.Fatal("expected a rejection")
	}
	if _, err := client.Edit(context.Background(), EditRequest{Image: pngBytes, Prompt: "  "}); err == nil {
		t.Fatal("an empty instruction must be refused")
	}
}

// A backend that only draws must not advertise editing.
func TestFallbackReportsEditingOnlyWhenABackendCanEdit(t *testing.T) {
	drawOnly := &stubGenerator{profile: "comfy", healthy: true}
	if NewFallback(drawOnly, nil).EditingCapable() {
		t.Fatal("a draw-only backend cannot edit")
	}
	editing := &stubEditor{stubGenerator: stubGenerator{profile: "ecnu-image", healthy: true}}
	combined := NewFallback(editing, nil)
	if !combined.EditingCapable() {
		t.Fatal("an editing backend should be reported as such")
	}
	result, err := combined.Edit(context.Background(), EditRequest{Image: pngBytes, Prompt: "改"})
	if err != nil || result == nil {
		t.Fatalf("edit through the editor: %v", err)
	}
}

type stubEditor struct {
	stubGenerator
	edits int
}

func (s *stubEditor) Edit(_ context.Context, _ EditRequest) (*Result, error) {
	s.edits++
	return &Result{Profile: s.profile, Images: []Image{{Data: pngBytes, MIME: "image/png", Width: 512, Height: 512}}}, nil
}

func TestECNUSizesAreTheOnesTheEndpointAccepts(t *testing.T) {
	want := map[string]bool{"512x512": true, "768x768": true, "1024x1024": true, "1280x720": true, "720x1280": true}
	if len(ecnuSizes) != len(want) {
		t.Fatalf("size set changed: %v", ecnuSizes)
	}
	for _, size := range ecnuSizes {
		key := fmt.Sprintf("%dx%d", size[0], size[1])
		if !want[key] {
			t.Fatalf("unexpected size %s", key)
		}
	}
}
