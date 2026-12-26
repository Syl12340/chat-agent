package presentation

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"chat-agent/internal/interactive"
)

// Problems lists field paths for a composed card that would fail Validate.
// The presentation tool returns these verbatim so the model can repair a card
// once instead of silently shipping a blank surface.
func Problems(view *View) []string {
	if view == nil {
		return []string{"view: 缺少卡片"}
	}
	var out []string
	if view.Protocol != Protocol || (view.Version != Version && view.Version != CompositionVersion) {
		out = append(out, "view.protocol/version: 需要 ca.presentation v2")
	}
	budget, knownSurface := budgets[view.Surface]
	if !knownSurface {
		out = append(out, fmt.Sprintf("view.surface: 不支持 %q（可用 panel 或 strip）", view.Surface))
	}
	if strings.TrimSpace(view.Fallback) == "" {
		out = append(out, "view.fallback: 必须提供一句话纯文本摘要")
	} else if utf8.RuneCountInString(view.Fallback) > 1000 {
		out = append(out, "view.fallback: 超过 1000 字")
	}
	if utf8.RuneCountInString(view.Title) > 60 {
		out = append(out, "view.title: 超过 60 字")
	}
	nodes := 0
	problemsNode(&view.Root, "view.root", 1, &nodes, view.Version, &out)
	if view.Surface == Strip && view.Root.Type != "follow_up_strip" {
		out = append(out, "view.root.type: strip 的根节点必须是 follow_up_strip")
	}
	if knownSurface {
		if nodes > budget.Nodes {
			out = append(out, fmt.Sprintf("view.root: 节点数 %d 超过 %s 的预算 %d", nodes, view.Surface, budget.Nodes))
		}
		if raw, err := json.Marshal(view); err == nil && len(raw) > budget.Bytes {
			out = append(out, fmt.Sprintf("view: 大小 %d 字节超过 %s 的预算 %d 字节", len(raw), view.Surface, budget.Bytes))
		}
	}
	if len(out) == 0 {
		if err := Validate(view); err != nil {
			out = append(out, "view: "+err.Error())
		}
	}
	return out
}

var knownNodeTypes = map[string]bool{
	"stack": true, "row": true, "steps": true, "compare_cards": true,
	"chart": true, "diagram": true, "quiz": true, "form_compact": true,
	"calc_interactive": true, "artifact_diff": true, "text": true, "callout": true,
	"empty_state": true, "metric": true, "progress": true, "table": true,
	"actions": true, "choice_cards": true, "follow_up_strip": true,
	"guided_step": true,
}

func problemsNode(node *Node, path string, depth int, count *int, version int, out *[]string) {
	*count++
	if node.Type == "" {
		*out = append(*out, path+".type: 缺少组件类型")
		return
	}
	if !knownNodeTypes[node.Type] {
		*out = append(*out, fmt.Sprintf("%s.type: 未知组件类型 %q", path, node.Type))
		return
	}
	if node.Tone != "" && node.Tone != "muted" && node.Tone != "info" && node.Tone != "success" && node.Tone != "warning" && node.Tone != "danger" {
		*out = append(*out, fmt.Sprintf("%s.tone: 无效色调 %q（可用 muted/info/success/warning/danger）", path, node.Tone))
	}
	if utf8.RuneCountInString(node.Text) > 1000 {
		*out = append(*out, path+".text: 超过 1000 字")
	}
	if utf8.RuneCountInString(node.Label) > 120 {
		*out = append(*out, path+".label: 超过 120 字")
	}
	switch node.Type {
	case "text", "callout", "empty_state":
		if strings.TrimSpace(node.Text) == "" {
			*out = append(*out, path+".text: 不能为空")
		}
	case "metric":
		if strings.TrimSpace(node.Label) == "" {
			*out = append(*out, path+".label: 指标需要 label")
		}
		if strings.TrimSpace(node.Value) == "" {
			*out = append(*out, path+".value: 指标需要 value")
		}
	case "progress":
		if node.Progress == nil {
			*out = append(*out, path+".progress: 需要 0 到 1 的数值")
		} else if *node.Progress < 0 || *node.Progress > 1 {
			*out = append(*out, fmt.Sprintf("%s.progress: %v 超出 0 到 1", path, *node.Progress))
		}
	case "table":
		if len(node.Headers) == 0 {
			*out = append(*out, path+".headers: 表格需要表头")
		}
		for i, row := range node.Rows {
			if len(row) != len(node.Headers) {
				*out = append(*out, fmt.Sprintf("%s.rows[%d]: 列数 %d 与表头 %d 不一致", path, i, len(row), len(node.Headers)))
			}
		}
	case "compare_cards":
		if len(node.Children) < 2 || len(node.Children) > 5 {
			*out = append(*out, fmt.Sprintf("%s.children: compare_cards 需要 2–5 个方案，实际 %d", path, len(node.Children)))
		}
	case "stack", "row", "steps":
		if len(node.Children) == 0 {
			*out = append(*out, path+".children: 容器不能为空")
		}
	case "guided_step":
		if len(node.Children) < 2 || len(node.Children) > 8 {
			*out = append(*out, fmt.Sprintf("%s.children: guided_step 需要 2–8 个步骤，实际 %d", path, len(node.Children)))
		}
		for i, step := range node.Children {
			if strings.TrimSpace(step.Text) == "" && strings.TrimSpace(step.Label) == "" {
				*out = append(*out, fmt.Sprintf("%s.children[%d]: 每个步骤需要 text 或 label", path, i))
			}
		}
	case "calc_interactive":
		problemsCalculator(node, path, out)
	case "chart", "diagram", "quiz", "form_compact":
		prefix := node.Type + "."
		if node.Type == "form_compact" {
			prefix = "quiz."
		}
		if len(node.Component) == 0 {
			*out = append(*out, path+".component: 缺少 chat-ui 组件定义")
		} else if component, err := interactive.ParseComponent(string(node.Component)); err != nil {
			*out = append(*out, path+".component: 无法解析 chat-ui 定义: "+err.Error())
		} else if !strings.HasPrefix(component.Type, prefix) {
			*out = append(*out, fmt.Sprintf("%s.component.type: %q 需要以 %q 开头", path, component.Type, prefix))
		}
	case "artifact_diff":
		if strings.TrimSpace(node.Label) == "" {
			*out = append(*out, path+".label: 差异预览需要 label（文件路径）")
		}
		if strings.TrimSpace(node.Text) == "" {
			*out = append(*out, path+".text: 差异预览需要 text")
		}
	case "actions", "choice_cards", "follow_up_strip":
		if len(node.Actions) == 0 {
			*out = append(*out, path+".actions: 至少需要一个动作")
		}
		for i, action := range node.Actions {
			if !safeID.MatchString(action.ID) {
				*out = append(*out, fmt.Sprintf("%s.actions[%d].id: 无效动作标识 %q", path, i, action.ID))
			}
			if strings.TrimSpace(action.Label) == "" {
				*out = append(*out, fmt.Sprintf("%s.actions[%d].label: 缺少按钮文字", path, i))
			}
		}
	}
	if version == Version && node.Type != "stack" && node.Type != "row" && node.Type != "actions" && node.Type != "text" &&
		node.Type != "callout" && node.Type != "empty_state" && node.Type != "metric" && node.Type != "progress" && node.Type != "table" {
		*out = append(*out, fmt.Sprintf("%s.type: v1 卡片不支持 %q", path, node.Type))
	}
	for i := range node.Children {
		problemsNode(&node.Children[i], fmt.Sprintf("%s.children[%d]", path, i), depth+1, count, version, out)
	}
}

func problemsCalculator(node *Node, path string, out *[]string) {
	expected := map[string]int{"linear_budget": 2, "compound_growth": 3, "quota_matrix": 3}
	want, ok := expected[node.Formula]
	if !ok {
		*out = append(*out, fmt.Sprintf("%s.formula: 未知公式 %q（可用 linear_budget / compound_growth / quota_matrix）", path, node.Formula))
		return
	}
	if len(node.Sliders) != want {
		*out = append(*out, fmt.Sprintf("%s.sliders: 公式 %s 需要 %d 个滑块，实际 %d 个", path, node.Formula, want, len(node.Sliders)))
	}
	for i, slider := range node.Sliders {
		p := fmt.Sprintf("%s.sliders[%d]", path, i)
		switch {
		case strings.TrimSpace(slider.Label) == "":
			*out = append(*out, p+".label: 缺少滑块名称")
		case slider.Min < 0 || slider.Max > 1e9 || slider.Max <= slider.Min:
			*out = append(*out, fmt.Sprintf("%s: min=%v max=%v 无效（需要 0 ≤ min < max ≤ 1e9）", p, slider.Min, slider.Max))
		case slider.Step <= 0 || slider.Step > slider.Max-slider.Min:
			*out = append(*out, fmt.Sprintf("%s.step: %v 无效（需要 0 < step ≤ max-min）", p, slider.Step))
		case slider.Default < slider.Min || slider.Default > slider.Max:
			*out = append(*out, fmt.Sprintf("%s.default: %v 超出 [min,max]", p, slider.Default))
		case node.Formula == "compound_growth" && i > 0 && slider.Max > 100:
			*out = append(*out, fmt.Sprintf("%s.max: compound_growth 的利率/期数上限不能超过 100", p))
		}
	}
}
