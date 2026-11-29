// Package embedding talks to the campus platform's text and multimodal embedding
// endpoint.
//
// It is deliberately a thin client: the platform owns the model, the vector size
// and the normalisation, and this package only carries bytes in and numbers out.
// Nothing here decides what a vector means.
package embedding

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Config struct {
	// BaseURL is the platform root, for example https://chat.ecnu.edu.cn/open/api/v1.
	BaseURL string
	APIKey  string
	// Model defaults to ecnu-embedding-small. Use ecnu-embedding-vl for pictures or
	// for a different vector size.
	Model   string
	Timeout time.Duration
}

// Model names the endpoint documents today.
const (
	ModelSmall = "ecnu-embedding-small"
	ModelVL    = "ecnu-embedding-vl"
)

const (
	maxBatch     = 32
	maxTextRunes = 8192
	maxImageByte = 5 << 20
	// Dimensions accepted by the multimodal model only.
	minDimension = 1024
	maxDimension = 4096
)

// Input is one thing to embed: text, a picture, or both.
//
// Mixing them in one batch is allowed by the endpoint and is the reason this type
// exists instead of a []string.
type Input struct {
	Text  string
	Image []byte
}

// Vector is one returned embedding.
type Vector []float32

type Client struct {
	endpoint string
	key      string
	model    string
	client   *http.Client
}

// New returns nil when the platform is not configured, so a capability nobody set
// up does not exist.
func New(c Config) *Client {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	key := strings.TrimSpace(c.APIKey)
	if base == "" || key == "" {
		return nil
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil
	}
	model := strings.TrimSpace(c.Model)
	if model == "" {
		model = ModelSmall
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Client{
		endpoint: base + "/embeddings",
		key:      key,
		model:    model,
		client:   &http.Client{Timeout: timeout},
	}
}

func (c *Client) Enabled() bool { return c != nil }

func (c *Client) Model() string {
	if c == nil {
		return ""
	}
	return c.model
}

// Multimodal reports whether this model can take pictures.
func (c *Client) Multimodal() bool {
	if c == nil {
		return false
	}
	return c.model == ModelVL
}

// Embed returns one vector per input, in the same order.
//
// A failed batch is an error, not a shorter slice: a caller that gets three vectors
// back for four inputs and lines them up by index would silently attach the wrong
// meaning to a record.
func (c *Client) Embed(ctx context.Context, inputs []Input) ([]Vector, error) {
	if c == nil {
		return nil, errors.New("未配置向量服务")
	}
	if len(inputs) == 0 {
		return nil, errors.New("没有要向量化的内容")
	}
	if len(inputs) > maxBatch {
		return nil, fmt.Errorf("单次最多 %d 项，收到 %d 项", maxBatch, len(inputs))
	}
	payload := make([]any, 0, len(inputs))
	for _, input := range inputs {
		prepared, err := c.prepare(input)
		if err != nil {
			return nil, err
		}
		payload = append(payload, prepared)
	}
	body, err := json.Marshal(map[string]any{"model": c.model, "input": payload})
	if err != nil {
		return nil, errors.New("无法构造向量请求")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("无法构造向量请求")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("向量服务不可用：%v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, errors.New("读取向量响应失败")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("向量接口返回 HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errors.New("向量接口返回了无法解析的内容")
	}
	if len(parsed.Data) != len(payload) {
		return nil, fmt.Errorf("向量接口返回 %d 项，请求了 %d 项", len(parsed.Data), len(payload))
	}
	// Trust the reported index rather than the slice order: the endpoint documents
	// index as "与请求顺序一致", and if it ever stops being, honouring the field is
	// the difference between a wrong answer and a caught one.
	out := make([]Vector, len(parsed.Data))
	for _, item := range parsed.Data {
		if item.Index < 0 || item.Index >= len(out) || len(item.Embedding) == 0 {
			return nil, errors.New("向量接口返回了越界或空的向量")
		}
		if out[item.Index] != nil {
			return nil, errors.New("向量接口返回了重复的索引")
		}
		out[item.Index] = Vector(item.Embedding)
	}
	for i, vector := range out {
		if vector == nil {
			return nil, fmt.Errorf("向量接口缺少第 %d 项", i)
		}
	}
	return out, nil
}

// prepare turns one Input into the JSON value the endpoint expects.
//
// Text alone stays a plain string, which is what the text-only model requires; only
// the multimodal model and only when a picture is present uses the object form.
func (c *Client) prepare(input Input) (any, error) {
	text := strings.TrimSpace(input.Text)
	if len([]rune(text)) > maxTextRunes {
		return nil, fmt.Errorf("文本超过 %d 个字符", maxTextRunes)
	}
	if len(input.Image) == 0 {
		if text == "" {
			return nil, errors.New("空内容无法向量化")
		}
		return text, nil
	}
	if !c.Multimodal() {
		return nil, fmt.Errorf("模型 %s 只接受文本；图片需要 %s", c.model, ModelVL)
	}
	if len(input.Image) > maxImageByte {
		return nil, fmt.Errorf("图片超过 %d 字节", maxImageByte)
	}
	mime, ok := sniffImageMIME(input.Image)
	if !ok {
		return nil, errors.New("只接受 PNG 或 JPEG 图片")
	}
	if text == "" {
		return map[string]string{"image": dataURL(mime, input.Image)}, nil
	}
	return map[string]string{"text": text, "image": dataURL(mime, input.Image)}, nil
}

func dataURL(mime string, data []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// sniffImageMIME reads the magic bytes: the endpoint accepts only complete
// base64 data URLs and refuses anything it cannot identify.
func sniffImageMIME(data []byte) (string, bool) {
	switch {
	case len(data) > 8 && bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", true
	case len(data) > 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg", true
	}
	return "", false
}

// Cosine returns the similarity of two vectors, or false when they cannot be
// compared.
//
// Vectors from different models are not comparable, and neither are vectors of
// different length; saying so is better than returning a number that looks like a
// score.
func Cosine(a, b Vector) (float64, bool) {
	if len(a) == 0 || len(a) != len(b) {
		return 0, false
	}
	var dot, normA, normB float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		normA += float64(a[i]) * float64(a[i])
		normB += float64(b[i]) * float64(b[i])
	}
	if normA == 0 || normB == 0 {
		return 0, false
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB)), true
}
