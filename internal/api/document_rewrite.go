package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"chat-agent/internal/probe"
)

// A live-document rewrite only ever replaces the selected passage. The model
// sees the selection plus three lines of read-only context, never the whole
// document, and is told to answer with the replacement alone.
const rewriteSystemPrompt = "你是文档编辑助手。用户给出一段选中的文本和前后文，以及一条修改指令。" +
	"只返回替换【选中的文本】之后的完整文本：不要解释，不要代码围栏，不要重复上下文，也不要输出任何前后缀。" +
	"未被要求修改的标点、空白、链接和 Markdown 标记必须原样保留。若指令无法执行，就原样返回选中的文本。"

const rewriteMaxSelection = 4000
const rewriteMaxContext = 8000
const rewriteMaxInstruction = 300

type rewriteSelectionInput struct {
	Before      string `json:"before"`
	Selection   string `json:"selection"`
	After       string `json:"after"`
	Instruction string `json:"instruction"`
	// Optional original offsets, for logging/debugging. The server never trusts
	// them to slice a document it did not send.
	Start *int `json:"start"`
	End   *int `json:"end"`
}

func (s *Server) rewriteDocument(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.get(w, r); !ok {
		return
	}
	var input rewriteSelectionInput
	if !decodeInput(w, r, &input) {
		return
	}
	if strings.TrimSpace(input.Selection) == "" || utf8.RuneCountInString(input.Selection) > rewriteMaxSelection ||
		utf8.RuneCountInString(input.Before) > rewriteMaxContext || utf8.RuneCountInString(input.After) > rewriteMaxContext ||
		utf8.RuneCountInString(input.Instruction) > rewriteMaxInstruction {
		fail(w, http.StatusBadRequest, "选中的文本或改写指令无效")
		return
	}
	instruction := strings.TrimSpace(input.Instruction)
	if instruction == "" {
		instruction = "保持原意，让表达更清晰"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	replacement, err := s.rewriteSelection(ctx, instruction, input)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "改写暂时不可用，请稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"replacement": replacement, "model": s.config.Agent.Model})
}

func rewriteUserPrompt(input rewriteSelectionInput, instruction string) string {
	var b strings.Builder
	b.WriteString("请按用户指令修改下面【选中的文本】，只返回替换这一段之后的文本。\n\n")
	b.WriteString("【上文（只读上下文，不要改动，也不要输出）】\n")
	b.WriteString(input.Before)
	b.WriteString("\n【选中的文本（只替换这一部分）】\n<<<\n")
	b.WriteString(input.Selection)
	b.WriteString("\n>>>\n【下文（只读上下文，不要改动，也不要输出）】\n")
	b.WriteString(input.After)
	b.WriteString("\n\n【用户指令】\n")
	b.WriteString(instruction)
	b.WriteString("\n")
	return b.String()
}

// rewriteSelection runs one tool-less probe turn with a private session. It
// never touches the conversation journal, quotas or the main run coordinator.
func (s *Server) rewriteSelection(ctx context.Context, instruction string, input rewriteSelectionInput) (string, error) {
	cfg := s.config.Agent
	cfg.Tools = nil
	cfg.MaxTurns = 1
	cfg.MaxToolCalls = 0
	cfg.MaxOutputTokens = 1600
	cfg.DisableBuiltinClock = true
	cfg.ContinuousRun = false
	cfg.SystemPrompt = rewriteSystemPrompt
	cfg.HostPrompt = ""
	cfg.Reference = ""
	cfg.Guards = nil
	cfg.DecisionGate = nil
	cfg.Approvals = nil
	cfg.InteractiveApproval = false
	cfg.Recorder = nil
	cfg.ResumePlan = ""
	cfg.PrepareStep = nil
	cfg.CheckRun = nil
	cfg.RequeueSupplement = nil
	cfg.PreserveHistory = false
	cfg.PinnedMessages = nil
	cfg.ReplyOnly = false
	cfg.Proactive = false
	cfg.UntrustedInput = false
	cfg.SessionID = ""
	cfg.RoleID = ""
	cfg.RequestID = ""
	cfg.HistoryFloor = 0
	cfg.ContextBytes = 0
	cfg.KeepRecentTurns = 0
	cfg.Thinking = ""
	cfg.ReasoningEffort = ""
	sess := probe.NewSession()
	agent, err := probe.New(cfg, sess)
	if err != nil {
		return "", err
	}
	if err := probe.Run(ctx, agent, 55*time.Second, rewriteUserPrompt(input, instruction), nil); err != nil {
		return "", err
	}
	messages := sess.Messages()
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "assistant" && strings.TrimSpace(messages[i].Content) != "" {
			return cleanReplacement(messages[i].Content), nil
		}
	}
	return "", errors.New("模型没有返回改写内容")
}

// cleanReplacement strips the one thinkable wrapper: a single fenced block.
// Any other text is the model's answer and is kept verbatim (the diff UI will
// let the person accept or reject it hunk by hunk).
func cleanReplacement(text string) string {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "```") && strings.HasSuffix(trimmed, "```") && strings.Count(trimmed, "```") == 2 {
		if i := strings.IndexByte(trimmed, '\n'); i >= 0 {
			trimmed = strings.TrimSuffix(trimmed[i+1:], "```")
		}
	}
	return strings.Trim(trimmed, "\n")
}
