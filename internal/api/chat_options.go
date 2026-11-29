package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"chat-agent/internal/modelconfig"
	"chat-agent/internal/probe"
)

// This is an explicit server allowlist. The browser cannot choose an endpoint,
// supply provider credentials, or turn an embedding/image generator into chat.
type ChatModel struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Vision   bool     `json:"vision"`
	Thinking []string `json:"thinking"`
	// ContextWindow is the provider's advertised prompt capacity in tokens. Zero
	// means the deployment does not state one: the page then shows how many
	// tokens the last request carried without a percentage, because a share of a
	// guessed denominator would look like the measured counts beside it.
	ContextWindow int `json:"context_window,omitempty"`
}

func (s *Server) chatModels() []ChatModel {
	models := s.staticChatModels()
	seen := make(map[string]bool, len(models))
	for i := range models {
		if models[i].ContextWindow == 0 {
			models[i].ContextWindow = s.config.ContextWindow
		}
		seen[models[i].ID] = true
	}
	if s.modelConfigs != nil {
		for _, route := range s.modelConfigs.List() {
			if !seen[route.ID] {
				models = append(models, ChatModel{ID: route.ID, Label: route.Label, Vision: route.Vision, Thinking: route.Thinking, ContextWindow: s.config.ContextWindow})
				seen[route.ID] = true
			}
		}
	}
	return models
}

func (s *Server) staticChatModels() []ChatModel {
	var models []ChatModel
	if len(s.config.ChatModels) > 0 {
		models = append(models, s.config.ChatModels...)
	} else {
		u, _ := url.Parse(s.config.Agent.BaseURL)
		if u != nil && u.Scheme == "https" && strings.EqualFold(u.Host, "chat.ecnu.edu.cn") && strings.TrimRight(u.Path, "/") == "/open/api/v1" {
			models = []ChatModel{
				{ID: "ecnu-max", Label: "ECNU Max", ContextWindow: 512000, Vision: true, Thinking: []string{"off", "medium", "high", "ultra"}},
				{ID: "ecnu-plus", Label: "ECNU Plus", ContextWindow: 256000, Vision: true, Thinking: []string{"off", "medium", "high", "ultra"}},
			}
			if id := s.config.Agent.Model; id != "" && id != "ecnu-max" && id != "ecnu-plus" {
				models = append(models, ChatModel{ID: id, Label: id, Thinking: []string{"off"}})
			}
		} else {
			id := s.config.Agent.Model
			if id == "" {
				id = "demo"
			}
			models = []ChatModel{{ID: id, Label: id, Thinking: []string{"off"}}}
		}
	}
	return models
}

func (s *Server) chatOptions(w http.ResponseWriter, r *http.Request) {
	defaultModel := s.config.Agent.Model
	if defaultModel == "" {
		defaultModel = "demo"
	}
	writeJSON(w, 200, map[string]any{"default_model": defaultModel, "default_thinking": "off", "models": s.chatModels()})
}

type chatSelection struct {
	Model, WireModel, BaseURL, APIKey, Thinking, Effort, ProviderThinking string
	Vision                                                                bool
}

func (s *Server) applyChatSelection(c *probe.Config, choice chatSelection) {
	// A startup utility model is configured for the startup endpoint. A route to
	// a different endpoint uses its own selected model for compaction.
	if strings.TrimRight(choice.BaseURL, "/") != strings.TrimRight(s.config.Agent.BaseURL, "/") {
		c.UtilityModel = ""
	}
	c.Demo = choice.Model == "demo" && choice.BaseURL == "" && choice.APIKey == ""
	c.Model, c.BaseURL, c.APIKey = choice.WireModel, choice.BaseURL, choice.APIKey
	c.Thinking, c.ReasoningEffort = choice.ProviderThinking, choice.Effort
	c.Timeout = s.chatTimeout(choice)
	if choice.Thinking != "off" {
		c.MaxOutputTokens = s.config.ThinkingMaxOutput
	}
}

func (s *Server) selectChat(model, thinking string) (chatSelection, error) {
	if model == "" {
		model = s.config.Agent.Model
		if model == "" {
			model = "demo"
		}
	}
	if thinking == "" {
		thinking = "off"
	}
	candidates := s.staticChatModels()
	dynamic, dynamicOK := s.modelRoute(model)
	if dynamicOK {
		candidates = []ChatModel{{ID: dynamic.ID, Label: dynamic.Label, Vision: dynamic.Vision, Thinking: dynamic.Thinking}}
	}
	for _, candidate := range candidates {
		if candidate.ID != model {
			continue
		}
		allowed := false
		for _, level := range candidate.Thinking {
			allowed = allowed || level == thinking
		}
		if !allowed {
			return chatSelection{}, errors.New("所选模型不支持这个思考档位，请重新选择")
		}
		choice := chatSelection{Model: model, WireModel: model, BaseURL: s.config.Agent.BaseURL, APIKey: s.config.Agent.APIKey, Thinking: thinking, Vision: candidate.Vision}
		if dynamicOK {
			choice.WireModel, choice.BaseURL, choice.APIKey = dynamic.Model, dynamic.BaseURL, dynamic.APIKey
		}
		if (choice.WireModel == "ecnu-max" || choice.WireModel == "ecnu-plus") && len(candidate.Thinking) > 1 {
			choice.ProviderThinking = "disabled"
			if thinking != "off" {
				choice.ProviderThinking = "enabled"
				if choice.WireModel == "ecnu-max" {
					choice.Effort = map[string]string{"medium": "low", "high": "high", "ultra": "max"}[thinking]
				} else {
					choice.Effort = map[string]string{"medium": "low", "high": "medium", "ultra": "xhigh"}[thinking]
				}
			}
		} else if thinking != "off" {
			return chatSelection{}, errors.New("此模型尚未配置思考参数协议")
		}
		return choice, nil
	}
	return chatSelection{}, errors.New("模型未在服务器的对话允许列表中")
}

func (s *Server) modelRoute(id string) (modelconfig.Route, bool) {
	if s.modelConfigs == nil {
		return modelconfig.Route{}, false
	}
	return s.modelConfigs.Get(id)
}

func (s *Server) chatTimeout(choice chatSelection) time.Duration {
	if choice.Thinking != "off" {
		return max(s.config.Agent.Timeout, 120*time.Second)
	}
	return s.config.Agent.Timeout
}

// Public config is deliberately narrow; it never exposes Config/APIKey.
func validChatModels(models []ChatModel, defaultModel string) bool {
	if len(models) == 0 {
		return true
	}
	if len(models) > 16 {
		return false
	}
	seen := map[string]bool{}
	found := false
	for _, model := range models {
		if strings.TrimSpace(model.ID) == "" || len(model.ID) > 128 || seen[model.ID] || len(model.Label) > 128 || len(model.Thinking) == 0 || len(model.Thinking) > 4 || model.ContextWindow < 0 || model.ContextWindow > 10_000_000 {
			return false
		}
		seen[model.ID] = true
		found = found || model.ID == defaultModel
		off := false
		levels := map[string]bool{}
		for _, level := range model.Thinking {
			if levels[level] || (level != "off" && level != "medium" && level != "high" && level != "ultra") {
				return false
			}
			if level != "off" && model.ID != "ecnu-max" && model.ID != "ecnu-plus" {
				return false
			}
			levels[level] = true
			off = off || level == "off"
		}
		if !off {
			return false
		}
	}
	return found
}

// Reserved for an operator's explicit allowlist; no dynamic provider/model
// discovery on every page load and no silent fallback on generation failure.
func ParseChatModels(value string) ([]ChatModel, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	var models []ChatModel
	d := json.NewDecoder(strings.NewReader(value))
	d.DisallowUnknownFields()
	var extra any
	if len(value) > 16<<10 || d.Decode(&models) != nil || d.Decode(&extra) != io.EOF {
		return nil, errors.New("invalid CHAT_CHAT_MODELS JSON")
	}
	return models, nil
}
