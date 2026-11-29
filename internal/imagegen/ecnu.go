package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"time"
)

// EditRequest asks a backend to change a picture it is given.
//
// It is separate from Request because editing starts from bytes that already exist
// rather than from a description, and a backend that can draw may still be unable
// to edit. Callers must check for ImageEditor before promising the capability.
type EditRequest struct {
	Image  []byte
	Prompt string
	// Width and Height describe the source, so the result can report the size it
	// actually kept.
	Width  int
	Height int
}

// ImageEditor is implemented by backends that can modify an existing picture.
type ImageEditor interface {
	Edit(context.Context, EditRequest) (*Result, error)
}

// ECNU talks to the campus platform's own image endpoint.
//
// It is a different shape of backend from the ComfyUI bridge: one call, one
// picture, no queue, no seed, no negative prompt, five legal sizes. What it does
// not need is a tunnel to a machine with a GPU, which is the reason it exists here
// at all - the local renderer is better when it is reachable, and this one is
// reachable when the laptop is asleep.
type ECNU struct {
	endpoint     string
	editEndpoint string
	key          string
	model        string
	client       *http.Client
	maxBytes     int64
}

type ECNUConfig struct {
	// BaseURL is the platform root, for example https://chat.ecnu.edu.cn/open/api/v1.
	BaseURL string
	APIKey  string
	// Model defaults to ecnu-image.
	Model   string
	Timeout time.Duration
}

const (
	// ecnuSizes is the whole set the endpoint accepts. Anything else is rejected
	// upstream, so a request is mapped onto the nearest one rather than failing.
	ecnuMaxPrompt = 1024
	ecnuMaxBytes  = 24 << 20
)

// ecnuSizes is ordered so a tie in aspect ratio resolves consistently.
var ecnuSizes = [][2]int{{512, 512}, {768, 768}, {1024, 1024}, {1280, 720}, {720, 1280}}

// NewECNU returns nil when the platform is not configured, matching New's
// contract: a capability nobody configured must not exist.
func NewECNU(c ECNUConfig) *ECNU {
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
		model = "ecnu-image"
	}
	timeout := c.Timeout
	if timeout <= 0 {
		// The endpoint renders on demand; a short timeout would turn a slow picture
		// into a failure the user cannot tell apart from a refusal.
		timeout = 3 * time.Minute
	}
	return &ECNU{
		endpoint:     base + "/images/generations",
		editEndpoint: base + "/images/edits",
		key:          key,
		model:        model,
		client:       &http.Client{Timeout: timeout},
		maxBytes:     ecnuMaxBytes,
	}
}

func (e *ECNU) Enabled() bool { return e != nil }

func (e *ECNU) Profiles() []string {
	// Defensive: a caller may still hand a typed nil through the interface.
	if e == nil {
		return nil
	}
	return []string{e.model}
}

func (e *ECNU) DefaultProfile() string {
	if e == nil {
		return ""
	}
	return e.model
}

// Healthy is always true: there is no cheap way to probe the endpoint without
// spending a generation, and reporting the capability as down on a guess would
// hide a working tool. A real failure surfaces when a call is made.
func (e *ECNU) Healthy() bool { return e != nil }

func (e *ECNU) Status(context.Context) Status {
	if e == nil {
		return Status{Reason: "未配置校园平台图像接口"}
	}
	return Status{
		Ready:    true,
		Profiles: []string{e.model},
		Default:  e.model,
		Details: map[string]any{
			"backend": "ecnu",
			"model":   e.model,
			"note":    "固定尺寸：" + ecnuSizeList() + "；不支持随机种子与反向提示词",
		},
	}
}

func ecnuSizeList() string {
	parts := make([]string, 0, len(ecnuSizes))
	for _, size := range ecnuSizes {
		parts = append(parts, fmt.Sprintf("%dx%d", size[0], size[1]))
	}
	return strings.Join(parts, "、")
}

// fitSize picks the legal size closest to what was asked for.
//
// Aspect ratio decides first, because a square request squeezed into 1280x720 looks
// wrong in a way a slightly smaller square does not; area breaks the tie so the
// result lands near the requested budget. Distances are logarithmic so a 2x miss is
// the same size of error in either direction.
func fitSize(width, height int) (int, int) {
	if width <= 0 || height <= 0 {
		return 512, 512
	}
	ratio := math.Log(float64(width) / float64(height))
	area := math.Log(float64(width) * float64(height))
	best := ecnuSizes[0]
	bestScore := math.Inf(1)
	for _, size := range ecnuSizes {
		shape := math.Abs(ratio - math.Log(float64(size[0])/float64(size[1])))
		scale := math.Abs(area - math.Log(float64(size[0]*size[1])))
		score := shape*4 + scale
		if score < bestScore {
			best, bestScore = size, score
		}
	}
	return best[0], best[1]
}

// Generate renders one picture.
//
// It asks for base64 rather than a URL because the URLs the endpoint returns are
// gone after a day: downloading now and storing the bytes is the only way the
// picture still exists when the conversation is reopened tomorrow.
func (e *ECNU) Generate(ctx context.Context, req Request) (*Result, error) {
	if e == nil {
		return nil, ErrUnavailable
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return nil, errors.New("图像提示词不能为空")
	}
	if len([]rune(prompt)) > ecnuMaxPrompt {
		return nil, fmt.Errorf("提示词超过 %d 个字符，校园平台接口不接受", ecnuMaxPrompt)
	}
	width, height := fitSize(req.Width, req.Height)
	body, err := json.Marshal(map[string]any{
		"model":           e.model,
		"prompt":          prompt,
		"size":            fmt.Sprintf("%dx%d", width, height),
		"response_format": "b64_json",
	})
	if err != nil {
		return nil, errors.New("无法构造图像请求")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("无法构造图像请求")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+e.key)
	resp, err := e.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, e.maxBytes))
	if err != nil {
		return nil, fmt.Errorf("%w：读取响应失败", ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		// The endpoint puts nothing useful in the body for a plain HTTP failure, so
		// the status is all that can honestly be reported.
		return nil, fmt.Errorf("图像接口返回 HTTP %d", resp.StatusCode)
	}
	return e.decodePayload(raw, width, height)
}

// Edit changes an existing picture instead of drawing a new one.
//
// The endpoint takes the source as multipart, and unlike generation the prompt is
// passed through untouched: no expansion, no translation. What comes back is the
// same payload shape, so the decoding is shared.
func (e *ECNU) Edit(ctx context.Context, req EditRequest) (*Result, error) {
	if e == nil {
		return nil, ErrUnavailable
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return nil, errors.New("编辑指令不能为空")
	}
	if len([]rune(prompt)) > ecnuMaxPrompt {
		return nil, fmt.Errorf("编辑指令超过 %d 个字符，校园平台接口不接受", ecnuMaxPrompt)
	}
	if len(req.Image) == 0 {
		return nil, errors.New("缺少要编辑的图片")
	}
	sourceMIME, ok := sniffImageMIME(req.Image)
	if !ok {
		return nil, errors.New("要编辑的内容不是可识别的图片")
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("model", e.model); err != nil {
		return nil, errors.New("无法构造图像编辑请求")
	}
	if err := writer.WriteField("prompt", prompt); err != nil {
		return nil, errors.New("无法构造图像编辑请求")
	}
	if err := writer.WriteField("response_format", "b64_json"); err != nil {
		return nil, errors.New("无法构造图像编辑请求")
	}
	part, err := writer.CreateFormFile("image", "source."+extensionFor(sourceMIME))
	if err != nil {
		return nil, errors.New("无法构造图像编辑请求")
	}
	if _, err := part.Write(req.Image); err != nil {
		return nil, errors.New("无法构造图像编辑请求")
	}
	if err := writer.Close(); err != nil {
		return nil, errors.New("无法构造图像编辑请求")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.editEndpoint, &body)
	if err != nil {
		return nil, errors.New("无法构造图像编辑请求")
	}
	httpReq.Header.Set("Content-Type", writer.FormDataContentType())
	httpReq.Header.Set("Authorization", "Bearer "+e.key)
	resp, err := e.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w：%v", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, e.maxBytes))
	if err != nil {
		return nil, fmt.Errorf("%w：读取响应失败", ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("图像编辑接口返回 HTTP %d", resp.StatusCode)
	}
	// The edit keeps the source's shape, so the caller is told the source size
	// rather than a size it never chose.
	return e.decodePayload(raw, req.Width, req.Height)
}

// decodePayload turns one response body into a Result, refusing all the ways it can
// quietly not be a picture.
func (e *ECNU) decodePayload(raw []byte, width, height int) (*Result, error) {
	var payload struct {
		Created int `json:"created"`
		// ErrMessage carries the refusal. The endpoint answers 200 with this set
		// when the prompt is rejected, so a caller that only checks the status code
		// would treat a refusal as a success and then find no picture in it.
		ErrMessage string `json:"err_message"`
		Data       []struct {
			B64           string `json:"b64_json"`
			URL           string `json:"url"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("图像接口返回了无法解析的内容")
	}
	if msg := strings.TrimSpace(payload.ErrMessage); msg != "" {
		return nil, errors.New(msg)
	}
	if len(payload.Data) == 0 {
		return nil, errors.New("图像接口没有返回图片")
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.Data[0].B64))
	if err != nil || len(data) == 0 {
		return nil, errors.New("图像接口返回的图片数据无法解码")
	}
	mime, ok := sniffImageMIME(data)
	if !ok {
		return nil, errors.New("图像接口返回的不是可识别的图片")
	}
	return &Result{
		Profile: e.model,
		Images: []Image{{
			Data:   data,
			MIME:   mime,
			Name:   fmt.Sprintf("ecnu-image-%d.%s", payload.Created, extensionFor(mime)),
			Width:  width,
			Height: height,
		}},
	}, nil
}

// sniffImageMIME reads the magic bytes. The endpoint does not say what it encoded,
// and naming a file .png when it holds JPEG bytes breaks anything that trusts the
// extension.
func sniffImageMIME(data []byte) (string, bool) {
	switch {
	case len(data) > 8 && bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", true
	case len(data) > 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg", true
	case len(data) > 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp", true
	}
	return "", false
}

func extensionFor(mime string) string {
	switch mime {
	case "image/png":
		return "png"
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	}
	return "bin"
}

// Fallback tries the preferred backend and uses the other one when it cannot
// answer.
//
// The pair is not redundant: the local renderer is more capable, and the campus
// endpoint is more available. Asking the capable one first and the available one
// second is what "use the GPU when it is awake" means in code.
type Fallback struct {
	Primary Generator
	Backup  Generator
}

func NewFallback(primary, backup Generator) *Fallback {
	// A nil pointer stored in an interface is not a nil interface. Passing
	// NewECNU's nil result here would otherwise be handed to Profiles() as a
	// receiver and panic on the first call, so typed nils are flattened first.
	primary, backup = unwrapNil(primary), unwrapNil(backup)
	if primary == nil && backup == nil {
		return nil
	}
	if primary == nil {
		return &Fallback{Primary: backup, Backup: nil}
	}
	if backup == nil {
		return &Fallback{Primary: primary, Backup: nil}
	}
	return &Fallback{Primary: primary, Backup: backup}
}

// unwrapNil reports a Generator that holds a nil pointer as plain nil.
func unwrapNil(g Generator) Generator {
	if g == nil {
		return nil
	}
	if value := reflect.ValueOf(g); value.Kind() == reflect.Ptr && value.IsNil() {
		return nil
	}
	return g
}

func (f *Fallback) Enabled() bool { return f != nil && (f.Primary != nil || f.Backup != nil) }

func (f *Fallback) Profiles() []string {
	seen := map[string]bool{}
	var out []string
	for _, backend := range []Generator{f.Primary, f.Backup} {
		if backend == nil {
			continue
		}
		for _, profile := range backend.Profiles() {
			if !seen[profile] {
				seen[profile] = true
				out = append(out, profile)
			}
		}
	}
	sort.Strings(out)
	return out
}

func (f *Fallback) DefaultProfile() string {
	if f.Primary != nil {
		return f.Primary.DefaultProfile()
	}
	if f.Backup != nil {
		return f.Backup.DefaultProfile()
	}
	return ""
}

// Healthy reports whether anything can answer. A preferred backend that is down
// does not make the capability unavailable while the other one works.
func (f *Fallback) Healthy() bool {
	for _, backend := range []Generator{f.Primary, f.Backup} {
		if backend == nil {
			continue
		}
		if probe, ok := backend.(interface{ Healthy() bool }); ok {
			if probe.Healthy() {
				return true
			}
			continue
		}
		return true
	}
	return false
}

// Reason explains why nothing can answer, in words a person can act on.
//
// It reads cached state only: this is called while rendering the status endpoint,
// which must not wait on a tunnel that may not be there.
func (f *Fallback) Reason() string {
	if f == nil || f.Healthy() {
		return ""
	}
	for _, backend := range []Generator{f.Primary, f.Backup} {
		if backend == nil {
			continue
		}
		if explain, ok := backend.(interface{ Reason() string }); ok {
			if reason := explain.Reason(); reason != "" {
				return reason
			}
		}
	}
	return "图像生成服务当前不可用"
}

func (f *Fallback) Status(ctx context.Context) Status {
	if f == nil {
		return Status{Reason: "未配置图像生成服务"}
	}
	status := Status{Profiles: f.Profiles(), Default: f.DefaultProfile(), Details: map[string]any{}}
	if f.Primary != nil {
		primary := f.Primary.Status(ctx)
		status.Details["primary"] = primary.Details
		status.Ready = status.Ready || primary.Ready
		if !primary.Ready {
			status.Reason = primary.Reason
		}
	}
	if f.Backup != nil {
		backup := f.Backup.Status(ctx)
		status.Details["backup"] = backup.Details
		status.Ready = status.Ready || backup.Ready
		if !status.Ready && backup.Reason != "" {
			status.Reason = backup.Reason
		}
	}
	if status.Ready {
		status.Reason = ""
	}
	return status
}

func (f *Fallback) Generate(ctx context.Context, req Request) (*Result, error) {
	if f == nil {
		return nil, ErrUnavailable
	}
	var firstErr error
	for _, backend := range []Generator{f.Primary, f.Backup} {
		if backend == nil {
			continue
		}
		if probe, ok := backend.(interface{ Healthy() bool }); ok && !probe.Healthy() {
			continue
		}
		result, err := backend.Generate(ctx, req)
		if err == nil {
			return result, nil
		}
		// A refusal about the request itself will not become true on another
		// backend, so it is returned instead of trying the next one and producing a
		// second identical refusal.
		if errors.Is(err, ErrUnavailable) || errors.Is(err, errBackendUnreachable) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		return nil, err
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, ErrUnavailable
}

// EditingCapable reports whether any backend can edit. The tool is only offered
// when this is true, so the model is never handed a capability that would answer
// "not supported" for every call.
func (f *Fallback) EditingCapable() bool {
	if f == nil {
		return false
	}
	for _, backend := range []Generator{f.Primary, f.Backup} {
		if backend == nil {
			continue
		}
		if _, ok := backend.(ImageEditor); ok {
			return true
		}
	}
	return false
}

// Edit forwards to a backend that can actually edit. A backend that only draws is
// skipped rather than asked to do something it cannot.
func (f *Fallback) Edit(ctx context.Context, req EditRequest) (*Result, error) {
	if f == nil {
		return nil, ErrUnavailable
	}
	var unreachable error
	for _, backend := range []Generator{f.Primary, f.Backup} {
		if backend == nil {
			continue
		}
		if probe, ok := backend.(interface{ Healthy() bool }); ok && !probe.Healthy() {
			continue
		}
		editor, ok := backend.(ImageEditor)
		if !ok {
			continue
		}
		result, err := editor.Edit(ctx, req)
		if err == nil {
			return result, nil
		}
		if errors.Is(err, ErrUnavailable) {
			if unreachable == nil {
				unreachable = err
			}
			continue
		}
		return nil, err
	}
	if unreachable != nil {
		return nil, unreachable
	}
	return nil, errors.New("当前配置的图像后端不支持编辑")
}

// errBackendUnreachable marks a failure that says nothing about the request.
var errBackendUnreachable = errors.New("backend unreachable")
