package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"

	"chat-agent/internal/imagegen"
	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
)

// pluginHost is the narrow surface a built-in plugin receives. It hands out a
// prefixed logger and a per-plugin directory, and nothing else: no session
// access, no model key, no way to reach another plugin's data.
type pluginHost struct {
	id      string
	logger  *log.Logger
	dir     string
	allowed map[string]bool
}

func (h pluginHost) Logger() *log.Logger { return h.logger }

func (h pluginHost) DataDir() string { return h.dir }

func (h pluginHost) Allowed(permission string) bool {
	if h.allowed == nil {
		return false
	}
	return h.allowed[permission]
}

// newPluginHost builds the host for one plugin. Storage exists only when the
// manifest asked for it and the host actually granted that namespace: a declared
// permission is a request, not a directory.
func newPluginHost(manifest pluginapi.Manifest, dataDir string, policy pluginapi.Policy) pluginapi.Host {
	host := pluginHost{
		id:      manifest.Metadata.ID,
		logger:  log.New(os.Stderr, "plugin["+manifest.Metadata.ID+"] ", log.LstdFlags),
		allowed: map[string]bool{},
	}
	grantedStorage := false
	for _, namespace := range manifest.Spec.Permissions.Filesystem {
		if !policy.Grant(manifest.Metadata.ID, "filesystem:"+namespace) {
			continue
		}
		host.allowed["filesystem:"+namespace] = true
		grantedStorage = true
	}
	if grantedStorage && dataDir != "" {
		dir := filepath.Join(dataDir, "plugins", manifest.Metadata.ID)
		if err := os.MkdirAll(dir, 0o700); err == nil {
			host.dir = dir
		}
	}
	return host
}

// pluginTools turns admitted plugin tools into the tool definitions the harness
// executes. This is the single seam where a plugin capability becomes a model
// tool; everything after it — schema validation, guards, run recording, receipts
// — stays in the existing harness path.
//
// The wrap keeps the error surface identical to built-in tools so callers cannot
// tell a plugin tool from a core one.
func (s *Server) pluginTools(enable pluginapi.Enablement, sessionID, roleID string, applicationTurn bool) []probe.Tool {
	if s.plugins == nil {
		return nil
	}
	admission := s.plugins.Admit(enable)
	out := make([]probe.Tool, 0, len(admission.Tools))
	for _, loaded := range admission.Tools {
		if !s.hostToolAllowed(loaded.PluginID, loaded.Tool.Name, sessionID, applicationTurn) {
			continue
		}
		tool := loaded.Tool
		definition := probe.Tool{
			Name:                tool.Name,
			Description:         tool.Description,
			Usage:               tool.Usage,
			Prompt:              tool.Prompt,
			Kind:                tool.Kind,
			Present:             tool.Present,
			Order:               tool.Order,
			Timeout:             tool.Timeout,
			PollIDField:         tool.PollIDField,
			RequireStatusAction: tool.RequireStatusAction,
			Decision:            probe.DecisionRequirement(tool.Decision),
			Risk:                probe.RiskLevel(tool.Risk),
			ApprovalRequired:    tool.ApprovalRequired,
			ApprovalWhen:        tool.ApprovalWhen,
			Receipt:             probe.ReceiptCapability(tool.Receipt),
			Parameters:          tool.Parameters,
			// A plugin decides per step whether its tool is worth offering. The
			// conversion is the only place the host's step context becomes something a
			// plugin may read, so a condition cannot reach the session or the model.
			Available: func(_ context.Context, step probe.StepContext) (bool, error) {
				if tool.Available == nil {
					return true, nil
				}
				return tool.Available(pluginapi.TurnFacts{
					RoleID:      step.RoleID,
					SessionID:   step.SessionID,
					Number:      step.Number,
					UsedTools:   step.UsedTools,
					Proactive:   step.Proactive,
					ContainsURL: step.ContainsURL,
					RecentWeb:   step.RecentWeb,
				}), nil
			},
			Guard: func(_ context.Context, _ probe.ToolExecution) error {
				if !s.hostToolAllowed(loaded.PluginID, tool.Name, sessionID, applicationTurn) {
					return errors.New("当前会话的工具权限已撤销")
				}
				return nil
			},
			Execute: func(ctx context.Context, data json.RawMessage) (probe.ToolResult, error) {
				result, err := tool.Handler(ctx, data)
				if err != nil {
					return probe.ToolResult{}, err
				}
				out := probe.ToolResult{Output: result.Output}
				if len(result.Data) > 0 {
					out.Value = result.Data
				}
				if receipt := result.Receipt; receipt != nil {
					out.Receipt = &probe.BusinessReceipt{Store: receipt.Store, RoleID: roleID, OperationID: receipt.OperationID, ArgumentsSHA256: receipt.ArgumentsSHA256, EntityIDs: append([]string(nil), receipt.EntityIDs...), ResultingRevisions: append([]int(nil), receipt.ResultingRevisions...), OutcomeDigest: receipt.OutcomeDigest}
				}
				return out, nil
			},
		}
		out = append(out, definition)
	}
	return out
}

// toolCapabilities names what the current deployment may expose. The host policy
// decides: a plugin the operator switched off contributes no capability, and a
// plugin the host never granted a permission cannot open one. A zero policy (no
// configuration) exposes what the build ships, which keeps an unconfigured
// deployment working while still routing the decision through one place.
func (s *Server) toolCapabilities() pluginapi.Enablement {
	return s.pluginPolicy.Enablement(s.plugins)
}

// imageGenerator picks the image backend: a tunnelled remote bridge wins over the
// local CLI, because a configured tunnel means the operator deliberately moved the
// GPU elsewhere.
//
// Both constructors return nil when unconfigured. Returning a nil *Client through
// the Generator interface would make it non-nil and defeat every later check, so
// each branch tests the concrete value before assigning.
func imageGenerator(config Config) imagegen.Generator {
	remote := imagegen.NewRemote(config.ImageRemote)
	local := imagegen.New(config.Images)
	var localGenerator imagegen.Generator
	if local != nil && local.Enabled() {
		localGenerator = local
	}
	// The tunnel is preferred: it renders through the user's own GPU, which is both
	// free and more controllable. The campus endpoint is what keeps the capability
	// working when that machine is asleep, which is the usual case.
	preferred := localGenerator
	if remote != nil {
		preferred = remote
	}
	fallback := imagegen.NewECNU(config.ImageECNU)
	// NewFallback returns a concrete *Fallback. Returning that straight into the
	// Generator interface would wrap a nil pointer in a non-nil interface and defeat
	// every later "is image generation configured" check, so nil is returned here as
	// an untyped nil instead.
	combined := imagegen.NewFallback(preferred, fallback)
	if combined == nil {
		return nil
	}
	return combined
}

// imageAvailable reports whether image generation can be used right now. A tunnel
// backend is only available while its health probe succeeds, so the page can stop
// offering the capability the moment it drops; when a second backend can still
// answer, the capability stays.
func (s *Server) imageAvailable() bool {
	if s.imagegen == nil {
		return false
	}
	if probe, ok := s.imagegen.(interface{ Healthy() bool }); ok {
		return probe.Healthy()
	}
	return true
}

// imageUnavailableReason explains a missing capability in words the page can show.
// It must not block: it runs while rendering the status endpoint.
func (s *Server) imageUnavailableReason() string {
	if s.imagegen == nil {
		return "未配置图像生成服务"
	}
	if explain, ok := s.imagegen.(interface{ Reason() string }); ok {
		return explain.Reason()
	}
	return ""
}
