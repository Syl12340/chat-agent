package webtools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"time"
)

const (
	renderTimeout       = 7 * time.Second
	renderPageLimit     = 256 << 10
	renderResourceLimit = 768 << 10
	renderFetchLimit    = 10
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
func (c *Client) render(ctx context.Context, target *url.URL, document response) (Page, bool) {
	if c.browser == nil {
		return Page{}, false
	}
	select {
	case c.browser.slot <- struct{}{}:
		defer func() { <-c.browser.slot }()
	default:
		return Page{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", c.browser.socket)
	if err != nil {
		return Page{}, false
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
	return session.page()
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

func (b *browserSession) page() (Page, bool) {
	var targets struct {
		Items []struct {
			ID   string `json:"targetId"`
			Type string `json:"type"`
		} `json:"targetInfos"`
	}
	if b.call("Target.getTargets", nil, &targets) != nil {
		return Page{}, false
	}
	for _, target := range targets.Items {
		if target.Type == "page" {
			var attached struct {
				ID string `json:"sessionId"`
			}
			if b.call("Target.attachToTarget", map[string]any{"targetId": target.ID, "flatten": true}, &attached) != nil {
				return Page{}, false
			}
			b.id = attached.ID
			break
		}
	}
	if b.id == "" || b.call("Fetch.enable", nil, nil) != nil {
		return Page{}, false
	}
	var nav struct {
		Error string `json:"errorText"`
	}
	if b.call("Page.navigate", map[string]string{"url": b.url.String()}, &nav) != nil || nav.Error != "" {
		return Page{}, false
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	const expression = `document.readyState === "complete" && document.documentElement ? {html: document.documentElement.outerHTML.slice(0,262145), url: location.href} : null`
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
			return Page{}, false
		}
		if value := snapshot.Result.Value; value != nil && value.URL == b.url.String() {
			body := bounded(value.HTML, renderPageLimit)
			page := ParsePage(value.URL, []byte(body), len(body) < len(value.HTML))
			if page.Kind != KindEmpty && !challengePage(page.Title, page.Content) {
				clip := bounded(page.Content, 12<<10)
				page.Truncated = page.Truncated || len(clip) < len(page.Content)
				page.Content = clip
				page.TextBytes = len(page.Content)
				page.Rendered = true
				return page, true
			}
		}
		select {
		case <-b.ctx.Done():
			return Page{}, false
		case <-ticker.C:
		}
	}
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
