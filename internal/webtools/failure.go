package webtools

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A web request can fail in several unrelated ways, and each one calls for a
// different next step: a blocked destination is final, a rate limit wants a wait,
// a parse failure wants a different query or source. Collapsing them into a single
// "web request failed" is why a failure used to tell the model nothing it could act
// on, and why the same mistake got retried unchanged.
type Failure struct {
	// Stage is where it broke: policy, transport, status, content or parse.
	Stage string `json:"stage"`
	// Code is the specific reason, stable enough for the model to branch on.
	Code    string `json:"code"`
	Message string `json:"message"`
	// Retryable says whether repeating the same request could ever work.
	Retryable bool `json:"retryable"`
	// RetryAfter is the server's own instruction, in seconds, when it gave one.
	RetryAfter int `json:"retry_after_seconds,omitempty"`
	// Suggestion is the next step that follows from this code, filled from the
	// classification table so a caller does not have to map codes to prose itself.
	Suggestion string `json:"suggestion,omitempty"`
	Status     int    `json:"http_status,omitempty"`
	Host       string `json:"host,omitempty"`
	// Endpoint names the source that failed when more than one was tried (a
	// search source), so "which engine" is not lost in a merged error.
	Endpoint string `json:"endpoint,omitempty"`
}

// classified returns a copy with the suggestion table applied. It is applied on
// read rather than at every construction site so a hand-built Failure still says
// what to do next.
func (f Failure) classified() Failure {
	if f.Suggestion == "" {
		f.Suggestion = suggestionFor(f.Code)
	}
	return f
}

// withSuggestion is the pointer form used where a Failure is stored in a payload: a
// caller that reads the field directly must see the next step, not only a caller that
// prints the error.
func (f *Failure) withSuggestion() *Failure {
	if f == nil {
		return nil
	}
	value := f.classified()
	return &value
}

func (f *Failure) Error() string {
	value := f.classified()
	message := value.Message
	if value.Status != 0 {
		message = fmt.Sprintf("%s (HTTP %d)", message, value.Status)
	}
	if value.Suggestion != "" {
		message += "；下一步：" + value.Suggestion
	}
	return fmt.Sprintf("%s [%s]", message, value.Code)
}

// MarshalJSON exists so a structured failure reaches the model with its suggestion
// attached, even when the whole Failure was written by hand at a call site.
func (f *Failure) MarshalJSON() ([]byte, error) {
	type plain Failure
	value := f.classified()
	return json.Marshal(plain(value))
}

const (
	StagePolicy    = "policy"
	StageTransport = "transport"
	StageStatus    = "status"
	StageContent   = "content"
	StageParse     = "parse"
)

// The codes exist so a caller can decide what to do without parsing prose.
const (
	CodeDNSFailed          = "DNS_FAILED"
	CodePrivateDestination = "PRIVATE_DESTINATION"
	CodeConnectTimeout     = "CONNECT_TIMEOUT"
	CodeTLSFailed          = "TLS_FAILED"
	CodeRedirectBlocked    = "REDIRECT_BLOCKED"
	CodeAccessDenied       = "ACCESS_DENIED"
	CodeLoginRequired      = "LOGIN_REQUIRED"
	CodeChallengeRequired  = "CHALLENGE_REQUIRED"
	CodeRateLimited        = "RATE_LIMITED"
	CodeNotFound           = "NOT_FOUND"
	CodeServerError        = "SERVER_ERROR"
	CodeUnsupportedType    = "UNSUPPORTED_CONTENT_TYPE"
	CodeOutputTruncated    = "OUTPUT_TRUNCATED"
	CodeSearchParseFailed  = "SEARCH_PARSE_FAILED"
	CodeNoResults          = "NO_RESULTS"
	CodeLowRelevance       = "LOW_RELEVANCE"
	CodeNeedsRender        = "NEEDS_RENDER"
	CodePolicyDenied       = "POLICY_DENIED"
	CodeInvalidURL         = "INVALID_URL"
	CodeUnknown            = "UNKNOWN"
)

// suggestions turns a code into the action that follows from it. The three answers
// that matter are "retry", "change the query or source", and "report it as
// unavailable"; a code that does not say which one it is leaves the model guessing,
// which is how the same failing request gets repeated.
var suggestions = map[string]string{
	CodeNoResults:          "查询本身没命中：换更宽或不同的说法再搜一次；没有更好的说法就如实说明没查到，不要拿空结果编答案。",
	CodeSearchParseFailed:  "这是解析问题而不是查询为空：该来源的结果页结构变了。换一个已配置的来源，或改用 web_fetch 直接读已知地址；不要原样重试。",
	CodeLowRelevance:       "返回的结果没有提到查询词：不要把列表当作答案或证据，换说法重搜或直接说明没查到。",
	CodeChallengeRequired:  "站点要求人工验证：原样重试不会成功，也不要用别的方式绕过；如实说明该站点当前不可自动读取。",
	CodeRateLimited:        "被限流：按 retry_after_seconds 等待或停止，不要在循环里重试，也不要换出口规避。",
	CodeAccessDenied:       "站点拒绝自动访问：如实说明限制，换来源或换地址。",
	CodeLoginRequired:      "该页需要登录：本工具不能登录，说明无法读取即可。",
	CodeNotFound:           "该地址不存在：换搜索结果里的其他地址。",
	CodeServerError:        "对方服务器出错：可稍后重试一次，仍失败就当作该来源暂不可用。",
	CodeDNSFailed:          "当前出口无法解析该域名：这是网络/出口问题，不要据此断言站点不存在。",
	CodeConnectTimeout:     "超时可能是一次性的：按预算最多重试一次，仍失败就报告当前网络不可达。",
	CodeTLSFailed:          "证书验证失败：重试无用，报告该站点不能安全读取。",
	CodeRedirectBlocked:    "重定向被拒绝（跳向非 HTTPS、内网/保留地址，或跳数超限）：改用最终公开地址；这是策略结论，不是网络抖动。",
	CodePrivateDestination: "目标解析到内网或保留地址：工具永远不访问，如实说明该边界，不要尝试绕过。",
	CodePolicyDenied:       "被出站策略拒绝：说明具体边界，不要换出口规避。",
	CodeUnsupportedType:    "该地址不是可读网页：换一个页面地址。",
	CodeOutputTruncated:    "内容已被截断：用引用继续读取，或交付已经拿到的部分并说明截断。",
	CodeNeedsRender:        "页面正文由脚本生成：只能说明静态读取拿不到正文，不要编造内容。",
	CodeInvalidURL:         "地址不合法：请输入公开 HTTP 或 HTTPS 网页地址。",
}

func suggestionFor(code string) string { return suggestions[code] }

// SuggestionFor is the exported form of the classification table, for callers that
// build their own payload and want the same next step the error would carry.
func SuggestionFor(code string) string { return suggestions[code] }

func failure(stage, code, message string) *Failure {
	return &Failure{Stage: stage, Code: code, Message: message}
}

// FailureOf extracts the structured reason from an error, so a caller can report
// it instead of a flattened string. Anything else becomes an opaque failure rather
// than being dropped.
func FailureOf(err error) *Failure {
	if err == nil {
		return nil
	}
	// errors.As rather than a type assertion: net/http wraps what a redirect policy
	// returns in a *url.Error, and the classification has to survive that wrapping.
	var named *Failure
	if errors.As(err, &named) {
		return named.withSuggestion()
	}
	if errors.Is(err, errRedirectBlocked) {
		return (&Failure{Stage: StagePolicy, Code: CodeRedirectBlocked, Message: "the site redirects elsewhere, and this client does not follow redirects"}).withSuggestion()
	}
	return &Failure{Stage: StageTransport, Code: "UNKNOWN", Message: err.Error(), Suggestion: suggestionFor(CodeUnknown)}
}

// retryAfterSeconds reads the server's wait instruction. A malformed or absurd
// value is ignored rather than turned into a long sleep.
func retryAfterSeconds(header http.Header, now time.Time) int {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 || seconds > 3600 {
			return 0
		}
		return seconds
	}
	if when, err := http.ParseTime(value); err == nil {
		seconds := int(when.Sub(now).Seconds())
		if seconds < 0 || seconds > 3600 {
			return 0
		}
		return seconds
	}
	return 0
}

// statusFailure turns a non-200 response into something actionable. A page that
// needs a login is not the same as one that does not exist, and neither is the
// same as being asked to slow down.
func statusFailure(resp *http.Response, host string, now time.Time) *Failure {
	out := &Failure{Stage: StageStatus, Status: resp.StatusCode, Host: host}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		out.Code, out.Message = CodeLoginRequired, "this page requires signing in, which this tool cannot do"
	case http.StatusForbidden:
		out.Code, out.Message = CodeAccessDenied, "the site refused the request; it may block automated clients"
	case http.StatusNotFound, http.StatusGone:
		out.Code, out.Message = CodeNotFound, "the page does not exist at this address"
	case http.StatusTooManyRequests:
		out.Code, out.Message = CodeRateLimited, "the site asked for fewer requests; do not retry in a loop"
		out.Retryable, out.RetryAfter = true, retryAfterSeconds(resp.Header, now)
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		out.Code, out.Message = CodeConnectTimeout, "the site did not answer in time"
		out.Retryable = true
	default:
		if resp.StatusCode >= 500 {
			out.Code, out.Message = CodeServerError, "the site reported its own failure"
			out.Retryable, out.RetryAfter = true, retryAfterSeconds(resp.Header, now)
			return out
		}
		out.Code, out.Message = CodeAccessDenied, "the site answered with an unexpected status"
	}
	return out
}

// scriptOrStyle matches the parts of a response that are code or styling rather
// than anything a reader would see. A challenge is judged on visible words: search
// engines ship "captcha" strings inside their own scripts on perfectly normal
// results pages, and matching those turned an ordinary page into "a human must
// intervene".
var scriptOrStyle = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>|<style\b[^>]*>.*?</style\s*>|<noscript\b[^>]*>.*?</noscript\s*>|<template\b[^>]*>.*?</template\s*>`)
var htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)

// visibleText strips the parts of an HTML document that a person never sees, so
// marker checks run against the words on the page instead of its source.
func visibleText(raw string) string {
	raw = scriptOrStyle.ReplaceAllString(raw, " ")
	raw = htmlComment.ReplaceAllString(raw, " ")
	return raw
}

// challengePage reports a page that is asking a human to prove they are one. It is
// checked before extraction because such a page has text, and returning that text
// as the article would be a confident lie. A search results page is checked the same
// way: the words have to be visible, not merely present in a script.
func challengePage(title, text string) bool {
	probe := strings.ToLower(visibleText(title) + " " + visibleText(text))
	for _, marker := range []string{
		"captcha", "are you a robot", "verify you are human", "verify you are a human",
		"unusual traffic", "unusual activity", "automated queries",
		"enable javascript and cookies to continue", "checking your browser",
		"人机验证", "验证码", "请完成安全验证", "请完成验证", "访问过于频繁",
	} {
		if strings.Contains(probe, marker) {
			return true
		}
	}
	return false
}

// noResultsPage reports a results page that honestly found nothing. It is a
// different outcome from a page this reader no longer understands: one means the
// query is empty, the other means the adapter is stale, and the model should react
// differently to each.
func noResultsPage(text string) bool {
	probe := strings.ToLower(visibleText(text))
	for _, marker := range []string{
		"there are no results", "no results for", "did not match any documents",
		"没有与此相关的结果", "未找到相关结果", "没有找到", "没有结果",
	} {
		if strings.Contains(probe, marker) {
			return true
		}
	}
	return false
}
