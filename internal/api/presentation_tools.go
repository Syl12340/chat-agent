package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"chat-agent/internal/presentation"
	"chat-agent/internal/probe"
)

func (s *Server) presentationTool(scope localTaskScope) probe.Tool {
	return probe.Tool{
		Name: "present_card", Kind: "edit", Order: 720, Timeout: 4 * time.Second,
		Description: "Show a declarative card alongside this reply. Use panel for composed content or strip for 2–3 next questions. All choices fill the draft and await Send.",
		Usage:       "view.root: stack/row with metric, text, steps, compare_cards, chart, diagram, quiz, form_compact, choice_cards, calc_interactive or artifact_diff. Chart/diagram/quiz/form_compact use component containing a complete chat-ui v1 definition. Actions are {id,label,effect:{type:'insert_draft',text}} (copy/toast/open_https also allowed on actions). Calculators take formula linear_budget (quantity, unit price), quota_matrix (units, capacity each, demand), or compound_growth (start, rate %, periods), and sliders [{label,min,max,step,default,unit}]. Use root follow_up_strip for surface strip. Diff must be a real excerpt from an observed change; label is the path and text is its preview. Supply plain-text fallback. Place the main answer in prose.",
		Parameters:  json.RawMessage(`{"type":"object","required":["view"],"properties":{"view":{"type":"object","required":["surface","root","fallback"],"properties":{"surface":{"type":"string","enum":["panel","strip"]},"title":{"type":"string"},"root":{"type":"object"},"fallback":{"type":"string"}},"additionalProperties":false}},"additionalProperties":false}`),
		Execute: func(ctx context.Context, raw json.RawMessage) (probe.ToolResult, error) {
			if err := ctx.Err(); err != nil {
				return probe.ToolResult{}, err
			}
			var input struct {
				View presentation.View `json:"view"`
			}
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if len(raw) > 8<<10 || d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
				return probe.ToolResult{}, errors.New("invalid card payload or card exceeds 8 KiB")
			}
			view := input.View
			if view.Review != nil || !safeAssistantCard(&view.Root, probe.ToolExternalContent(ctx)) || view.Fallback == "" ||
				(view.Surface != presentation.Panel && view.Surface != presentation.Strip) ||
				(view.Surface == presentation.Strip && view.Root.Type != "follow_up_strip") {
				return probe.ToolResult{}, errors.New("unsupported card or action")
			}
			view.Protocol, view.Version = presentation.Protocol, presentation.CompositionVersion
			view.TurnID = scope.RequestID
			digest := sha256.Sum256([]byte(scope.RequestID))
			view.ID = fmt.Sprintf("%s-%x", view.Surface, digest[:16])
			view.OperationID, view.MinApp, view.Revision = "", "", 0
			s.mu.Lock()
			item, err := s.surfaceStore().put(scope.SessionID, scope.RoleID, view, 0)
			s.mu.Unlock()
			if err != nil {
				return probe.ToolResult{}, err
			}
			return encoded(map[string]any{"surface_id": item.ID, "revision": item.Revision})
		},
	}
}

func safeAssistantCard(node *presentation.Node, external bool) bool {
	for _, action := range node.Actions {
		switch action.Effect.Type {
		case "insert_draft", "copy", "toast", "open_https":
			if action.Effect.View != nil || len(action.Effect.Patch) > 0 {
				return false
			}
			if external && action.Effect.Type == "open_https" {
				return false
			}
		default:
			return false
		}
	}
	for i := range node.Children {
		if !safeAssistantCard(&node.Children[i], external) {
			return false
		}
	}
	return true
}
