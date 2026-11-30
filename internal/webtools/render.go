package webtools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"net"
	"net/url"
	"time"
)

const (
	renderTimeout       = 7 * time.Second
	renderPageLimit     = 256 << 10
	renderResourceLimit = 768 << 10
	renderFetchLimit    = 10
	ScreenshotLimit     = 768 << 10
	screenshotWidth     = 1000
	screenshotHeight    = 760
)

type browserRenderer struct {
	socket string
	slot   chan struct{}
}

type browserMessage struct {
	ID      int             `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Session string          `json:"sessionId,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type browserSession struct {
	client   *Client
	ctx      context.Context
	conn     net.Conn
	messages *bufio.Scanner
	seq      int
	id       string
	url      *url.URL
	document response
	served   bool
	fetches  int
}

// render is an optional second attempt after a successful static fetch found
// no readable text. All browser requests are still fetched by this client.
func (c *Client) render(ctx context.Context, target *url.URL, document response, screenshot bool) (Page, []byte, bool) {
	if c.browser == nil {
		return Page{}, nil, false
	}
	select {
	case c.browser.slot <- struct{}{}:
		defer func() { <-c.browser.slot }()
	default:
		return Page{}, nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.browser.socket)
	if err != nil {
		return Page{}, nil, false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	messages := bufio.NewScanner(conn)
	messages.Buffer(make([]byte, 4096), 2<<20)
	messages.Split(splitBrowserMessages)
	normalized := *target
	if normalized.Path == "" {
		normalized.Path = "/"
	}
	session := &browserSession{client: c, ctx: ctx, conn: conn, messages: messages, url: &normalized, document: document}
	return session.page(screenshot)
}

// Screenshot captures the current viewport of a public HTML page. It opens a
// fresh browser observation and returns the actual URL alongside the PNG.
func (c *Client) Screenshot(ctx context.Context, value string) ([]byte, string, error) {
	if !c.BrowserEnabled() {
		return nil, "", failure(StageContent, CodeNeedsRender, "there is no configured browser for screenshots")
	}
	target, err := parseURL(value)
	if err != nil {
		return nil, "", err
	}
	withoutFragment(target)
	document, err := c.get(ctx, target, requestSpec{limit: pageLimit})
	if err != nil {
		return nil, "", err
	}
	if document.Kind != "text/html" || document.Truncated {
		return nil, "", failure(StageContent, CodeUnsupportedType, "a screenshot requires an HTML page within the document size limit")
	}
	if document.FinalURL != nil {
		target = document.FinalURL
	}
	page := ParsePage(target.String(), document.Body, false)
	if challengePage(page.Title, page.Content) {
		return nil, "", failure(StageContent, CodeChallengeRequired, "the site returned a verification page")
	}
	rendered, image, ok := c.render(ctx, target, document, true)
	if !ok {
		return nil, "", failure(StageContent, CodeNeedsRender, "the isolated browser could not capture this page within the screenshot limits")
	}
	return image, rendered.URL, nil
}

func splitBrowserMessages(data []byte, atEOF bool) (int, []byte, error) {
	if separator := bytes.IndexByte(data, 0); separator >= 0 {
		return separator + 1, data[:separator], nil
	}
	if atEOF && len(data) != 0 {
		return 0, nil, errors.New("incomplete browser message")
	}
	return 0, nil, nil
}

func (b *browserSession) send(method string, params any) (int, error) {
	var raw json.RawMessage
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			return 0, err
		}
		raw = data
	}
	b.seq++
	frame, err := json.Marshal(browserMessage{ID: b.seq, Method: method, Session: b.id, Params: raw})
	if err != nil {
		return 0, err
	}
	_, err = b.conn.Write(append(frame, 0))
	return b.seq, err
}

func (b *browserSession) call(method string, params any, result any) error {
	id, err := b.send(method, params)
	if err != nil {
		return err
	}
	for b.messages.Scan() {
		var message browserMessage
		if err := json.Unmarshal(b.messages.Bytes(), &message); err != nil {
			return err
		}
		if b.id != "" && message.Session == b.id && message.Method == "Fetch.requestPaused" {
			if err := b.resource(message.Params); err != nil {
				return err
			}
		}
		if message.ID != id {
			continue
		}
		if len(message.Error) > 0 {
			return errors.New("browser command failed: " + method)
		}
		if result != nil {
			return json.Unmarshal(message.Result, result)
		}
		return nil
	}
	return errors.New("browser connection closed")
}

func (b *browserSession) page(screenshot bool) (Page, []byte, bool) {
	var targets struct {
		Items []struct {
			ID   string `json:"targetId"`
			Type string `json:"type"`
		} `json:"targetInfos"`
	}
	if b.call("Target.getTargets", nil, &targets) != nil {
		return Page{}, nil, false
	}
	for _, target := range targets.Items {
		if target.Type == "page" {
			var attached struct {
				ID string `json:"sessionId"`
			}
			if b.call("Target.attachToTarget", map[string]any{"targetId": target.ID, "flatten": true}, &attached) != nil {
				return Page{}, nil, false
			}
			b.id = attached.ID
			break
		}
	}
	if b.id == "" || b.call("Fetch.enable", nil, nil) != nil {
		return Page{}, nil, false
	}
	if screenshot && b.call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": screenshotWidth, "height": screenshotHeight, "deviceScaleFactor": 1, "mobile": false,
	}, nil) != nil {
		return Page{}, nil, false
	}
	var nav struct {
		Error string `json:"errorText"`
	}
	if b.call("Page.navigate", map[string]string{"url": b.url.String()}, &nav) != nil || nav.Error != "" {
		return Page{}, nil, false
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	const expression = `document.readyState === "complete" && document.documentElement ? {html: document.documentElement.outerHTML.slice(0,262145), url: location.href} : null`
	var ready bool
	for {
		var snapshot struct {
			Result struct {
				Value *struct {
					HTML string `json:"html"`
					URL  string `json:"url"`
				} `json:"value"`
			} `json:"result"`
		}
		err := b.call("Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true}, &snapshot)
		if err != nil {
			return Page{}, nil, false
		}
		if value := snapshot.Result.Value; value != nil && value.URL == b.url.String() {
			body := bounded(value.HTML, renderPageLimit)
			page := ParsePage(value.URL, []byte(body), len(body) < len(value.HTML))
			if challengePage(page.Title, page.Content) {
				return Page{}, nil, false
			}
			if screenshot && ready {
				data, err := b.screenshot()
				return page, data, err == nil
			}
			ready = true
			if !screenshot && page.Kind != KindEmpty {
				clip := bounded(page.Content, 12<<10)
				page.Truncated = page.Truncated || len(clip) < len(page.Content)
				page.Content = clip
				page.TextBytes = len(page.Content)
				page.Rendered = true
				return page, nil, true
			}
		} else {
			ready = false
		}
		select {
		case <-b.ctx.Done():
			return Page{}, nil, false
		case <-ticker.C:
		}
	}
}

func (b *browserSession) screenshot() ([]byte, error) {
	var result struct {
		Data string `json:"data"`
	}
	if err := b.call("Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false}, &result); err != nil {
		return nil, err
	}
	if len(result.Data) > base64.StdEncoding.EncodedLen(ScreenshotLimit) {
		return nil, errors.New("screenshot exceeds the byte limit")
	}
	data, err := base64.StdEncoding.DecodeString(result.Data)
	if err != nil {
		return nil, err
	}
	size, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || len(data) > ScreenshotLimit || size.Width != screenshotWidth || size.Height != screenshotHeight {
		return nil, errors.New("invalid screenshot dimensions or size")
	}
	return data, nil
}
func (b *browserSession) resource(raw json.RawMessage) error {
	var event struct {
		ID      string `json:"requestId"`
		Type    string `json:"resourceType"`
		Request struct {
			URL    string `json:"url"`
			Method string `json:"method"`
		} `json:"request"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		return err
	}
	refuse := func() error {
		_, err := b.send("Fetch.failRequest", map[string]string{"requestId": event.ID, "errorReason": "BlockedByClient"})
		return err
	}
	target, err := parseURL(event.Request.URL)
	if err != nil || event.Request.Method != "GET" || origin(target) != origin(b.url) {
		return refuse()
	}
	withoutFragment(target)
	var res response
	switch event.Type {
	case "Document":
		if b.served || target.String() != b.url.String() {
			return refuse()
		}
		b.served = true
		res = b.document
	case "Script", "Stylesheet", "XHR", "Fetch":
		if b.fetches >= renderFetchLimit {
			return refuse()
		}
		b.fetches++
		res, err = b.client.get(b.ctx, target, requestSpec{
			limit: renderResourceLimit, accept: "*/*",
			policy: &requestPolicy{allowlist: true, originOnly: origin(b.url)},
		})
		if err != nil {
			return refuse()
		}
	default:
		return refuse()
	}
	if res.Truncated {
		return refuse()
	}
	headers := []map[string]string{}
	for name, values := range res.BrowserHeaders {
		for _, value := range values {
			headers = append(headers, map[string]string{"name": name, "value": value})
		}
	}
	_, err = b.send("Fetch.fulfillRequest", map[string]any{
		"requestId":       event.ID,
		"responseCode":    200,
		"responseHeaders": headers,
		"body":            base64.StdEncoding.EncodeToString(res.Body),
	})
	return err
}
