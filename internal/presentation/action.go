package presentation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// The closed set of user interactions a declarative surface may send back.
// Adding a name here is a protocol change: the server and the UI must agree on
// the payload shape, and the text below is all the model ever sees of it.
var surfaceActions = map[string]bool{
	"apply_params":  true,
	"select_option": true,
	"submit_form":   true,
	"next_step":     true,
}

// SurfaceAction is the HTTP request body for POST .../surfaces/{id}/action.
type SurfaceAction struct {
	SurfaceID   string          `json:"surface_id"`
	Revision    int             `json:"revision"`
	Action      string          `json:"action"`
	Payload     json.RawMessage `json:"payload"`
	TriggerTurn bool            `json:"trigger_turn"`
}

func ValidSurfaceAction(action string) bool { return surfaceActions[action] }

// Validate rejects unknown action names and keeps the payload small, flat and
// bounded: it is forwarded to a model turn and written to a journal.
func (a SurfaceAction) Validate() error {
	if !surfaceActions[a.Action] {
		return errors.New("不支持的卡片操作")
	}
	if a.Revision < 1 {
		return errors.New("卡片版本号无效")
	}
	if len(a.Payload) > 4<<10 {
		return errors.New("卡片操作内容超过 4 KiB")
	}
	if len(a.Payload) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(a.Payload))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil || payload == nil {
		return errors.New("卡片操作内容必须是 JSON 对象")
	}
	if decoder.More() {
		return errors.New("卡片操作内容必须是单个 JSON 对象")
	}
	return validateActionValue(payload, 0)
}

func validateActionValue(value any, depth int) error {
	if depth > 3 {
		return errors.New("卡片操作嵌套过深")
	}
	switch v := value.(type) {
	case nil, bool:
		return nil
	case string:
		if utf8.RuneCountInString(v) > 500 {
			return errors.New("卡片操作文本过长")
		}
	case json.Number:
		if _, err := v.Float64(); err != nil {
			return errors.New("卡片操作数值无效")
		}
	case []any:
		if len(v) > 16 {
			return errors.New("卡片操作列表过长")
		}
		for _, item := range v {
			if err := validateActionValue(item, depth+1); err != nil {
				return err
			}
		}
	case map[string]any:
		if len(v) > 16 {
			return errors.New("卡片操作字段过多")
		}
		for key, item := range v {
			if utf8.RuneCountInString(key) == 0 || utf8.RuneCountInString(key) > 40 {
				return errors.New("卡片操作字段名无效")
			}
			if err := validateActionValue(item, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("卡片操作包含不支持的值")
	}
	return nil
}

// TurnText is the structured user message injected when trigger_turn is set.
// The payload has already passed the whitelist above; this text is attributed
// to the person who clicked, never to the host.
func (a SurfaceAction) TurnText() string {
	payload := strings.TrimSpace(string(a.Payload))
	if payload == "" {
		payload = "{}"
	}
	return fmt.Sprintf("【卡片交互】用户刚刚在互动卡片上操作（surface_id=%s，revision=%d）。\n"+
		"action: %s\npayload: %s\n"+
		"请根据这次交互继续：如果用户调整了参数或做出了选择，就基于新值推演并更新卡片；不要重复用户已经确认的内容，也不要假设用户说过未出现在 payload 中的信息。",
		a.SurfaceID, a.Revision, a.Action, payload)
}
