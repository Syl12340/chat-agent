//go:build linux

package workspace

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"chat-agent/internal/webtools"
)

const shellWebCalls = 6

//go:embed shell_web.py
var shellWebClient []byte

type shellWebRequest struct {
	Action string `json:"action"`
	Value  string `json:"value"`
}

type shellWebResponse struct {
	Code    string            `json:"code"`
	Failure *webtools.Failure `json:"failure,omitempty"`
	Result  any               `json:"result,omitempty"`
}

type shellWebPage struct {
	URL       string          `json:"url"`
	Title     string          `json:"title"`
	Content   string          `json:"content"`
	PageID    string          `json:"page_id"`
	Revision  int             `json:"revision"`
	Links     []webtools.Link `json:"links,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
	Rendered  bool            `json:"rendered,omitempty"`
}

// The child inherits two pipes, never a socket. The host accepts a closed
// request schema and runs only the existing public web client's operations.
func (b *shellWebAccess) run(ctx context.Context, cmd *exec.Cmd, tmp string) (setupErr, runErr error) {
	b.dir = tmp
	if err := os.WriteFile(filepath.Join(tmp, "ca-web"), shellWebClient, 0700); err != nil {
		return err, nil
	}
	requests, childWriter, err := os.Pipe()
	if err != nil {
		return err, nil
	}
	defer requests.Close()
	defer childWriter.Close()
	childReader, responses, err := os.Pipe()
	if err != nil {
		return err, nil
	}
	defer childReader.Close()
	defer responses.Close()

	cmd.ExtraFiles = []*os.File{childWriter, childReader}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	_ = childWriter.Close()
	_ = childReader.Close()
	webCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer responses.Close()
		defer requests.Close()
		b.serve(webCtx, requests, responses)
	}()
	runErr = cmd.Wait()
	cancel()
	// Interrupt a blocked read or write even if a child inherited the pipes
	// and held them open. A broker request cannot outlive the operation.
	_ = requests.Close()
	_ = responses.Close()
	<-done
	return nil, runErr
}

func (b *shellWebAccess) serve(ctx context.Context, requests, responses *os.File) {
	scanner := bufio.NewScanner(requests)
	scanner.Buffer(make([]byte, 4096), 4096)
	for used := 0; ctx.Err() == nil && scanner.Scan(); used++ {
		reply := shellWebResponse{Code: "WEB_BUDGET_EXHAUSTED"}
		if used < shellWebCalls {
			var req shellWebRequest
			line := scanner.Bytes()
			decoder := json.NewDecoder(bytes.NewReader(line))
			decoder.DisallowUnknownFields()
			reply.Code = "INVALID_WEB_REQUEST"
			if json.Valid(line) && decoder.Decode(&req) == nil {
				reply = b.request(ctx, req)
			}
		}
		var payload bytes.Buffer
		encoder := json.NewEncoder(&payload)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(reply); err != nil || payload.Len() > 64<<10 {
			payload.Reset()
			payload.WriteString("{\"code\":\"WEB_RESPONSE_TOO_LARGE\"}\n")
		}
		if ctx.Err() != nil {
			return
		}
		if _, err := responses.Write(payload.Bytes()); err != nil || used >= shellWebCalls {
			return
		}
	}
}

func (b *shellWebAccess) request(ctx context.Context, req shellWebRequest) shellWebResponse {
	if strings.TrimSpace(req.Value) == "" || len(req.Value) > 2048 {
		return shellWebResponse{Code: "INVALID_WEB_REQUEST"}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if len(b.domains) != 0 {
		if req.Action != "get" {
			return shellWebResponse{Code: "INVALID_WEB_REQUEST"}
		}
		data, _, err := b.client.DownloadApproved(ctx, req.Value, 8<<20, b.domains)
		if err != nil {
			return shellWebFailure(err)
		}
		file, err := os.CreateTemp(b.dir, "ca-download-")
		if err != nil {
			return shellWebResponse{Code: "WEB_DOWNLOAD_WRITE_FAILED"}
		}
		_, writeErr := file.Write(data)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			_ = os.Remove(file.Name())
			return shellWebResponse{Code: "WEB_DOWNLOAD_WRITE_FAILED"}
		}
		return shellWebResponse{Code: "OK", Result: map[string]any{"path": file.Name(), "bytes": len(data)}}
	}
	switch req.Action {
	case "fetch":
		page, err := b.client.Fetch(ctx, req.Value)
		if err != nil {
			return shellWebFailure(err)
		}
		id, revision := b.client.Observations().Put(b.session, page)
		links := page.Links[:min(len(page.Links), 12)]
		return shellWebResponse{Code: "OK", Result: shellWebPage{
			URL: page.URL, Title: page.Title, Content: page.Content, PageID: id, Revision: revision,
			Links: links, Truncated: page.Truncated || len(links) < page.LinkCount, Rendered: page.Rendered,
		}}
	case "search":
		report, results, err := b.client.SearchDetailed(ctx, req.Value)
		if err != nil {
			return shellWebFailure(err)
		}
		return shellWebResponse{Code: report.Outcome, Failure: report.Failure, Result: results[:min(len(results), 8)]}
	default:
		return shellWebResponse{Code: "INVALID_WEB_REQUEST"}
	}
}

func shellWebFailure(err error) shellWebResponse {
	if errors.Is(err, context.DeadlineExceeded) {
		return shellWebResponse{Code: "WEB_TIMEOUT"}
	}
	if failure := webtools.FailureOf(err); failure != nil {
		return shellWebResponse{Code: failure.Code, Failure: failure}
	}
	return shellWebResponse{Code: "WEB_REQUEST_FAILED"}
}
