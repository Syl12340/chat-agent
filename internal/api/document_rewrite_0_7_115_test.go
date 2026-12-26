package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"chat-agent/internal/probe"
)

type rewriteStub struct {
	calls int
	got   probe.ModelRequest
	reply string
}

func (p *rewriteStub) Stream(_ context.Context, request probe.ModelRequest, _ func(probe.Event)) (probe.Message, error) {
	p.calls++
	p.got = request
	return probe.Message{Role: "assistant", Content: p.reply}, nil
}

func TestRewriteDocumentSendsOnlyTheSelectionAndContext(t *testing.T) {
	stub := &rewriteStub{reply: "更短的一句。"}
	cfg := probe.DefaultConfig()
	cfg.Model = "fixture"
	cfg.Provider = stub
	app, err := New(Config{Agent: cfg, DataDir: t.TempDir(), AccessToken: strings.Repeat("b", 40)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(context.Background()) })
	handler := app.Handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+strings.Repeat("b", 40))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	w := call("POST", "/api/sessions", "{}")
	if w.Code != 201 {
		t.Fatalf("session: %d %s", w.Code, w.Body.String())
	}
	var session sessionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	body := `{"before":"前一行\n前两行","selection":"原来的长句子。","after":"后一行","instruction":"精简","start":4,"end":9}`
	w = call("POST", "/api/sessions/"+session.ID+"/documents/rewrite", body)
	if w.Code != 200 {
		t.Fatalf("rewrite: %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Replacement string `json:"replacement"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Replacement != "更短的一句。" || stub.calls != 1 {
		t.Fatalf("replacement=%q calls=%d", out.Replacement, stub.calls)
	}
	prompt := stub.got.System + "\n"
	for _, message := range stub.got.Messages {
		prompt += message.Content + "\n"
	}
	for _, want := range []string{"原来的长句子。", "前一行", "后一行", "精简", "只返回"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt lost %q:\n%s", want, prompt)
		}
	}
	if len(stub.got.Tools) != 0 {
		t.Fatalf("rewrite turn must not offer tools: %+v", stub.got.Tools)
	}

	for _, bad := range []string{
		`{"selection":"","instruction":"精简"}`,
		`{"selection":"` + strings.Repeat("长", 4001) + `","instruction":"精简"}`,
		`{"selection":"x","instruction":"` + strings.Repeat("长", 301) + `"}`,
	} {
		if w := call("POST", "/api/sessions/"+session.ID+"/documents/rewrite", bad); w.Code != 400 {
			t.Fatalf("bad rewrite accepted: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestRewriteDocumentRequiresAuth(t *testing.T) {
	cfg := probe.DefaultConfig()
	cfg.Model = "fixture"
	cfg.Provider = &rewriteStub{reply: "x"}
	app, err := New(Config{Agent: cfg, DataDir: t.TempDir(), AccessToken: strings.Repeat("b", 40)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(context.Background()) })
	r := httptest.NewRequest("POST", "/api/sessions/x/documents/rewrite", strings.NewReader(`{"selection":"x"}`))
	w := httptest.NewRecorder()
	app.Handler().ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("unauthenticated rewrite: %d %s", w.Code, w.Body.String())
	}
}
