// Package execplane defines operations shared by otherwise independent executors.
package execplane

import (
	"context"
	"errors"
	"strings"
)

type Inspection struct {
	Kind      string `json:"kind"`
	Path      string `json:"path,omitempty"`
	Query     string `json:"query,omitempty"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
}

type InspectionResult struct {
	Kind      string   `json:"kind"`
	Path      string   `json:"path,omitempty"`
	StartLine int      `json:"start_line,omitempty"`
	Text      string   `json:"text,omitempty"`
	Entries   []string `json:"entries,omitempty"`
	Error     string   `json:"error,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

type ReadTarget interface {
	List(string) ([]string, error)
	Read(string) (string, error)
	Search(string) ([]string, error)
}

const InspectionSchema = `{"type":"array","minItems":1,"maxItems":10,"items":{"type":"object","properties":{"kind":{"type":"string","enum":["list","read","search"]},"path":{"type":"string","maxLength":256},"query":{"type":"string","maxLength":512},"start_line":{"type":"integer","minimum":1,"maximum":100000},"end_line":{"type":"integer","minimum":1,"maximum":100000}},"required":["kind"],"additionalProperties":false}}`

func ValidateInspection(items []Inspection) error {
	if len(items) == 0 || len(items) > 10 {
		return errors.New("batch_inspect needs between 1 and 10 read-only operations")
	}
	for _, item := range items {
		switch item.Kind {
		case "list":
			if len(item.Path) > 256 || item.Query != "" || item.StartLine != 0 || item.EndLine != 0 {
				return errors.New("list accepts a workspace path only")
			}
		case "search":
			if item.Path != "" || strings.TrimSpace(item.Query) == "" || len(item.Query) > 512 || item.StartLine != 0 || item.EndLine != 0 {
				return errors.New("search requires a nonempty query")
			}
		case "read":
			if item.Path == "" || len(item.Path) > 256 || item.Query != "" || item.StartLine < 0 || item.EndLine < 0 ||
				item.StartLine > 100000 || item.EndLine > 100000 ||
				(item.EndLine != 0 && item.StartLine > item.EndLine) {
				return errors.New("read requires a file path and a valid optional line range")
			}
		default:
			return errors.New("batch_inspect permits list, read and search only")
		}
	}
	return nil
}

func Inspect(ctx context.Context, target ReadTarget, items []Inspection) ([]InspectionResult, error) {
	if err := ValidateInspection(items); err != nil {
		return nil, err
	}
	results := make([]InspectionResult, 0, len(items))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out := InspectionResult{Kind: item.Kind, Path: item.Path}
		var err error
		switch item.Kind {
		case "list":
			path := item.Path
			if path == "" {
				path = "."
			}
			out.Entries, err = target.List(path)
		case "search":
			out.Entries, err = target.Search(item.Query)
		case "read":
			var text string
			text, err = target.Read(item.Path)
			if err == nil {
				lines := strings.Split(text, "\n")
				out.StartLine = max(1, item.StartLine)
				start := min(len(lines), out.StartLine-1)
				end := len(lines)
				if item.EndLine != 0 {
					end = min(end, item.EndLine)
				}
				if end-start > 160 {
					out.Truncated = true
					end = start + 160
				}
				out.Text = strings.Join(lines[start:end], "\n")
				if len(out.Text) > 1536 {
					out.Text = strings.ToValidUTF8(out.Text[:1536], "")
					out.Truncated = true
				}
			}
		}
		if len(out.Entries) > 16 {
			out.Entries, out.Truncated = out.Entries[:16], true
		}
		if err != nil {
			out.Error = err.Error()
		}
		results = append(results, out)
	}
	return results, nil
}
