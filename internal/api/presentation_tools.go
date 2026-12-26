package api

import (
	"bytes"
	"context"

	"encoding/json"
	"errors"
	"fmt"

	"io"
	"strings"
	"time"

	"chat-agent/internal/presentation"
	"chat-agent/internal/probe"
)

func (s *Server) presentationTool(scope localTaskScope) probe.Tool {
	return probe.Tool{
		Name: "present_card", Kind: "edit", Order: 720, Timeout: 4 * time.Second,
		Description: "Show a declarative card alongside this reply. Use panel for composed content or strip for 2–3 next questions. All choices fill the draft and await Send.",
		Usage:       "view.root: stack/row with metric, text, steps, guided_step (2–8 ordered children steps the learner pages with 上一步/下一步), compare_cards, chart, diagram, quiz, form_compact, choice_cards, calc_interactive or artifact_diff. Chart/diagram/quiz/form_compact use component containing a complete chat-ui v1 definition. Actions are {id,label,effect:{type:'insert_draft',text}} (copy/toast/open_https also allowed on actions). Calculators take formula linear_budget (quantity, unit price), quota_matrix (units, capacity each, demand), or compound_growth (start, rate %, periods), and sliders [{label,min,max,step,default,unit}]. Use root follow_up_strip for surface strip. Diff must be a real excerpt from an observed change; label is the path and text is its preview. Supply plain-text fallback. Place the main answer in prose.",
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
			view.Protocol, view.Version = presentation.Protocol, presentation.CompositionVersion
			view.TurnID = scope.RequestID
			view.ID = turnCardID(view.Surface, scope.RequestID)
			view.OperationID, view.MinApp, view.Revision = "", "", 0
			presentation.Normalize(&view)
			// Security gates are not repairable: review metadata and any effect
			// outside the assistant whitelist are refused outright.
			if view.Review != nil || !safeAssistantCard(&view.Root, probe.ToolExternalContent(ctx)) {
				return probe.ToolResult{}, errors.New("unsupported card or action")
			}
			problems := presentation.Problems(&view)
			if len(problems) > 0 {
				if !s.markSurfaceRepair(scope.RequestID) {
					return probe.ToolResult{}, fmt.Errorf("卡片校验失败（同一回合只允许一次自动重试）。请按这些字段修正后重新调用 present_card：\n- %s", strings.Join(problems, "\n- "))
				}
				// The turn's one repair already failed. Never store a broken
				// view: the person still gets the plain-text fallback.
				view = degradedSurface(view)
			}
			s.mu.Lock()
			item, err := s.surfaceStore().put(scope.SessionID, scope.RoleID, view, 0)
			s.mu.Unlock()
			if err != nil {
				return probe.ToolResult{}, err
			}
			result := map[string]any{"surface_id": item.ID, "revision": item.Revision}
			if len(problems) > 0 {
				result["degraded"] = true
				result["problems"] = problems
			}
			return encoded(result)
		},
	}
}

// degradedSurface keeps only the human-readable summary of a card that failed
// its one allowed repair: no component, no actions, no untrusted structure.
func degradedSurface(view presentation.View) presentation.View {
	text := strings.TrimSpace(view.Fallback)
	if text == "" {
		text = "这张互动卡片未能生成，已改用纯文本摘要。"
	}
	if runes := []rune(text); len(runes) > 600 {
		text = string(runes[:600]) + "…"
	}
	out := presentation.View{Protocol: presentation.Protocol, Version: presentation.CompositionVersion,
		Surface: presentation.Panel, TurnID: view.TurnID, ID: turnCardID(presentation.Panel, view.TurnID),
		Fallback: text, Root: presentation.Node{Type: "stack", Children: []presentation.Node{{Type: "text", Text: text}}}}
	if title := []rune(strings.TrimSpace(view.Title)); len(title) > 0 {
		if len(title) > 60 {
			title = title[:60]
		}
		out.Title = string(title)
	}
	return out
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
