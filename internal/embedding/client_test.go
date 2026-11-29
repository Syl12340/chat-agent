package embedding

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestClient(t *testing.T, model string, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &Client{
		endpoint: server.URL + "/embeddings",
		key:      "fixture-key",
		model:    model,
		client:   server.Client(),
	}, server
}

// The text-only model wants plain strings; mixing objects in is a batch the endpoint
// rejects, and a caller would only find out by trying.
func TestEmbedSendsStringsToTheTextModel(t *testing.T) {
	var got map[string]any
	client, _ := newTestClient(t, ModelSmall, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"object":"list","data":[{"index":0,"embedding":[0.1,0.2]},{"index":1,"embedding":[0.3,0.4]}]}`))
	})
	vectors, err := client.Embed(context.Background(), []Input{{Text: "干的不错"}, {Text: "一块石头"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(vectors) != 2 || len(vectors[0]) != 2 {
		t.Fatalf("vectors = %v", vectors)
	}
	inputs, ok := got["input"].([]any)
	if !ok || len(inputs) != 2 {
		t.Fatalf("input shape = %v", got["input"])
	}
	if _, isString := inputs[0].(string); !isString {
		t.Fatalf("the text model wants bare strings, got %T", inputs[0])
	}
}

// Pictures need the multimodal model and the object form with a complete data URL.
func TestEmbedSendsDataURLsToTheMultimodalModel(t *testing.T) {
	var got map[string]any
	client, _ := newTestClient(t, ModelVL, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"object":"list","data":[{"index":0,"embedding":[1,0,0]}]}`))
	})
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte("body")...)
	if _, err := client.Embed(context.Background(), []Input{{Image: png}}); err != nil {
		t.Fatal(err)
	}
	inputs := got["input"].([]any)
	first := inputs[0].(map[string]any)
	image, _ := first["image"].(string)
	if !strings.HasPrefix(image, "data:image/png;base64,") {
		t.Fatalf("image should be a complete data URL, got %q", image)
	}
	if _, hasText := first["text"]; hasText {
		t.Fatal("a picture-only input should not carry an empty text field")
	}
}

func TestEmbedRefusesPicturesOnTheTextModel(t *testing.T) {
	client, _ := newTestClient(t, ModelSmall, func(w http.ResponseWriter, r *http.Request) {
		t.Error("a picture must not reach a text-only model")
	})
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte("body")...)
	if _, err := client.Embed(context.Background(), []Input{{Image: png}}); err == nil {
		t.Fatal("expected a refusal")
	}
}

// A short answer is worse than none: the caller lines vectors up with inputs by
// index, so a missing vector would attach the wrong meaning to a record.
func TestEmbedRefusesACountMismatch(t *testing.T) {
	client, _ := newTestClient(t, ModelSmall, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"object":"list","data":[{"index":0,"embedding":[1,2]}]}`))
	})
	if _, err := client.Embed(context.Background(), []Input{{Text: "a"}, {Text: "b"}}); err == nil {
		t.Fatal("two inputs but one vector must fail")
	}
}

func TestEmbedRefusesDuplicateOrOutOfRangeIndexes(t *testing.T) {
	cases := map[string]string{
		"duplicate":  `{"data":[{"index":0,"embedding":[1]},{"index":0,"embedding":[2]}]}`,
		"out of range": `{"data":[{"index":0,"embedding":[1]},{"index":5,"embedding":[2]}]}`,
		"empty vector": `{"data":[{"index":0,"embedding":[1]},{"index":1,"embedding":[]}]}`,
	}
	for name, body := range cases {
		client, _ := newTestClient(t, ModelSmall, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		})
		if _, err := client.Embed(context.Background(), []Input{{Text: "a"}, {Text: "b"}}); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

func TestEmbedRejectsOversizedBatchesBeforeCalling(t *testing.T) {
	client, _ := newTestClient(t, ModelSmall, func(w http.ResponseWriter, r *http.Request) {
		t.Error("an oversized batch must not reach the network")
	})
	inputs := make([]Input, maxBatch+1)
	for i := range inputs {
		inputs[i] = Input{Text: "x"}
	}
	if _, err := client.Embed(context.Background(), inputs); err == nil {
		t.Fatal("expected a batch-size refusal")
	}
}

func TestCosineComparesOnlyComparableVectors(t *testing.T) {
	score, ok := Cosine(Vector{1, 0}, Vector{1, 0})
	if !ok || math.Abs(score-1) > 1e-9 {
		t.Fatalf("identical vectors = %v ok=%v", score, ok)
	}
	score, ok = Cosine(Vector{1, 0}, Vector{0, 1})
	if !ok || math.Abs(score) > 1e-9 {
		t.Fatalf("orthogonal vectors = %v ok=%v", score, ok)
	}
	// Mismatched lengths and empty vectors are not "score zero", they are not
	// comparable at all.
	if _, ok := Cosine(Vector{1, 2}, Vector{1, 2, 3}); ok {
		t.Fatal("different dimensions are not comparable")
	}
	if _, ok := Cosine(Vector{}, Vector{}); ok {
		t.Fatal("empty vectors are not comparable")
	}
	if _, ok := Cosine(Vector{0, 0}, Vector{1, 0}); ok {
		t.Fatal("a zero vector has no direction")
	}
}

func TestNewRefusesIncompleteConfiguration(t *testing.T) {
	if New(Config{}) != nil {
		t.Fatal("no configuration is no capability")
	}
	if New(Config{BaseURL: "https://chat.ecnu.edu.cn/open/api/v1"}) != nil {
		t.Fatal("a missing key is no capability")
	}
	if New(Config{BaseURL: "http://plain.example", APIKey: "k"}) != nil {
		t.Fatal("a plain-http endpoint must be refused")
	}
	client := New(Config{BaseURL: "https://chat.ecnu.edu.cn/open/api/v1", APIKey: "k"})
	if client == nil || !client.Enabled() || client.Model() != ModelSmall || client.Multimodal() {
		t.Fatalf("default client = %+v", client)
	}
}
