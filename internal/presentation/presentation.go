// Package presentation defines the finite, host-owned UI projection shared by
// tool cards and future persistent surfaces. It is deliberately not an HTML,
// script or arbitrary JSON extension point.
package presentation

import (
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"chat-agent/internal/interactive"
)

const Protocol = "ca.presentation"
const Version = 1
const CompositionVersion = 2

type Surface string

const (
	ToolCard Surface = "tool_card"
	Panel    Surface = "panel"
	Strip    Surface = "strip"
)

type Budget struct {
	Bytes, Nodes, Depth, Children int
}

var budgets = map[Surface]Budget{
	ToolCard: {Bytes: 8 << 10, Nodes: 40, Depth: 6, Children: 16},
	Panel:    {Bytes: 32 << 10, Nodes: 120, Depth: 8, Children: 32},
	Strip:    {Bytes: 2 << 10, Nodes: 8, Depth: 3, Children: 4},
}

type View struct {
	Protocol    string  `json:"protocol"`
	Version     int     `json:"version"`
	Surface     Surface `json:"surface"`
	ID          string  `json:"id,omitempty"`
	Revision    int     `json:"revision,omitempty"`
	OperationID string  `json:"operation_id,omitempty"`
	MinApp      string  `json:"min_app,omitempty"`
	// Title names the stored view in the client's surface list. Without it every
	// persistent surface is labelled by its type alone, so several of them look
	// identical.
	Title    string  `json:"title,omitempty"`
	TurnID   string  `json:"turn_id,omitempty"`
	Review   *Review `json:"review,omitempty"`
	Root     Node    `json:"root"`
	Fallback string  `json:"fallback,omitempty"`
}

type Review struct {
	ComponentID   string `json:"component_id"`
	CorrectOption string `json:"correct_option"`
	DocumentID    string `json:"document_id"`
	Revision      int    `json:"document_revision"`
	SHA256        string `json:"document_sha256"`
	Start         int    `json:"source_start"`
	End           int    `json:"source_end"`
}

type Node struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	Text      string          `json:"text,omitempty"`
	Label     string          `json:"label,omitempty"`
	Value     string          `json:"value,omitempty"`
	Unit      string          `json:"unit,omitempty"`
	Tone      string          `json:"tone,omitempty"`
	Progress  *float64        `json:"progress,omitempty"`
	Headers   []string        `json:"headers,omitempty"`
	Rows      [][]string      `json:"rows,omitempty"`
	Children  []Node          `json:"children,omitempty"`
	Actions   []Action        `json:"actions,omitempty"`
	Component json.RawMessage `json:"component,omitempty"`
	Sliders   []Slider        `json:"sliders,omitempty"`
	Formula   string          `json:"formula,omitempty"`
}

type Slider struct {
	Label   string  `json:"label"`
	Unit    string  `json:"unit,omitempty"`
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
	Step    float64 `json:"step"`
	Default float64 `json:"default"`
}

type Action struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	ExpectedRevision *int   `json:"expected_revision,omitempty"`
	Effect           Effect `json:"effect"`
}

type Effect struct {
	Type        string          `json:"type"`
	Text        string          `json:"text,omitempty"`
	URL         string          `json:"url,omitempty"`
	View        *View           `json:"view,omitempty"`
	Patch       json.RawMessage `json:"patch,omitempty"`
	OperationID string          `json:"operation_id,omitempty"`
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,80}$`)
var safeTurnID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var semver = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.-]+)?$`)

func ToolCardView(title, summary string) *View {
	if strings.TrimSpace(title) == "" {
		title = "工具"
	}
	children := []Node{{Type: "text", Text: clip(title, 160)}}
	if strings.TrimSpace(summary) != "" {
		children = append(children, Node{Type: "text", Text: clip(summary, 500), Tone: "muted"})
	}
	return &View{Protocol: Protocol, Version: Version, Surface: ToolCard,
		Root: Node{Type: "stack", Children: children}, Fallback: clip(strings.TrimSpace(title+" "+summary), 600)}
}

func clip(value string, n int) string {
	value = strings.TrimSpace(value)
	r := []rune(value)
	if len(r) <= n {
		return value
	}
	return string(r[:n]) + "…"
}

func Validate(view *View) error {
	if view == nil || view.Protocol != Protocol || (view.Version != Version && view.Version != CompositionVersion) {
		return errors.New("unsupported presentation protocol")
	}
	b, ok := budgets[view.Surface]
	if !ok {
		return errors.New("unsupported presentation surface")
	}
	if view.ID != "" && !safeID.MatchString(view.ID) {
		return errors.New("invalid presentation id")
	}
	if view.TurnID != "" && (view.Version != CompositionVersion || !safeTurnID.MatchString(view.TurnID)) {
		return errors.New("invalid presentation turn")
	}
	if view.Revision < 0 || view.OperationID != "" && !safeID.MatchString(view.OperationID) {
		return errors.New("invalid presentation revision or operation")
	}
	if view.MinApp != "" && !semver.MatchString(view.MinApp) {
		return errors.New("invalid minimum app version")
	}
	if utf8.RuneCountInString(view.Fallback) > 1000 {
		return errors.New("presentation fallback is too long")
	}
	if utf8.RuneCountInString(view.Title) > 60 {
		return errors.New("presentation title is too long")
	}
	raw, err := json.Marshal(view)
	if err != nil || len(raw) > b.Bytes {
		return errors.New("presentation exceeds byte budget")
	}
	nodes := 0
	if err = validateNode(&view.Root, 1, b, &nodes, view.Version); err != nil {
		return err
	}
	if view.Review != nil {
		review := view.Review
		quiz := view.ReviewQuiz()
		if view.Version != CompositionVersion || view.Surface != Panel || quiz == nil ||
			!QuizOption(quiz, review.CorrectOption) || !safeID.MatchString(review.DocumentID) ||
			len(review.SHA256) != 64 || review.Revision < 1 || review.Start < 0 ||
			review.End <= review.Start || review.End-review.Start > 12000 {
			return errors.New("invalid review definition")
		}
	}
	return nil
}

func (view *View) ReviewQuiz() *interactive.Component {
	if view.Review == nil {
		return nil
	}
	for _, child := range view.Root.Children {
		if child.Type == "quiz" {
			component, err := interactive.ParseComponent(string(child.Component))
			if err == nil && component.Type == "quiz.single_choice" && component.ID == view.Review.ComponentID {
				return component
			}
		}
	}
	return nil
}

func QuizOption(quiz *interactive.Component, id string) bool {
	options, _ := quiz.Props["options"].([]any)
	for _, option := range options {
		entry, _ := option.(map[string]any)
		if entry["id"] == id {
			return true
		}
	}
	return false
}

func validateNode(node *Node, depth int, budget Budget, count *int, version int) error {
	(*count)++
	if *count > budget.Nodes || depth > budget.Depth || len(node.Children) > budget.Children {
		return errors.New("presentation exceeds structural budget")
	}
	if node.ID != "" && !safeID.MatchString(node.ID) {
		return errors.New("invalid presentation node id")
	}
	if utf8.RuneCountInString(node.Text) > 1000 || utf8.RuneCountInString(node.Label) > 120 || utf8.RuneCountInString(node.Value) > 240 || utf8.RuneCountInString(node.Unit) > 40 {
		return errors.New("presentation text exceeds limit")
	}
	if node.Tone != "" && node.Tone != "muted" && node.Tone != "info" && node.Tone != "success" && node.Tone != "warning" && node.Tone != "danger" {
		return errors.New("invalid presentation tone")
	}
	isContainer := node.Type == "stack" || node.Type == "row" || node.Type == "steps" || node.Type == "compare_cards" || node.Type == "guided_step"
	prefix := ""
	switch node.Type {
	case "chart", "diagram", "quiz":
		prefix = node.Type + "."
	case "form_compact":
		prefix = "quiz."
	}
	switch {
	case len(node.Component) > 0 && prefix == "", len(node.Sliders) > 0 && node.Type != "calc_interactive",
		node.Formula != "" && node.Type != "calc_interactive":
		return errors.New("unexpected presentation node data")
	}
	switch node.Type {
	case "stack", "row", "steps", "compare_cards":
		if version == Version && node.Type != "stack" && node.Type != "row" {
			return errors.New("unsupported presentation node in v1")
		}
		if len(node.Children) == 0 {
			return errors.New("empty presentation container")
		}
	case "guided_step":
		if version == Version || len(node.Children) < 2 || len(node.Children) > 8 {
			return errors.New("invalid guided step")
		}
	case "chart", "diagram", "quiz", "form_compact":
		component, err := interactive.ParseComponent(string(node.Component))
		if version == Version || err != nil || !strings.HasPrefix(component.Type, prefix) {
			return errors.New("invalid embedded interactive component")
		}
	case "calc_interactive":
		if version == Version || !validCalculator(node) {
			return errors.New("invalid calculator")
		}
	case "artifact_diff":
		if version == Version || strings.TrimSpace(node.Label) == "" || node.Text == "" || strings.Count(node.Text, "\n") >= 40 {
			return errors.New("invalid diff preview")
		}
	case "text", "callout", "empty_state":
		if strings.TrimSpace(node.Text) == "" {
			return errors.New("empty presentation text")
		}
	case "metric":
		if strings.TrimSpace(node.Label) == "" || strings.TrimSpace(node.Value) == "" {
			return errors.New("invalid metric")
		}
	case "progress":
		if node.Progress == nil || *node.Progress < 0 || *node.Progress > 1 {
			return errors.New("invalid progress")
		}
	case "table":
		if len(node.Headers) == 0 || len(node.Headers) > 8 || len(node.Rows) > 20 {
			return errors.New("invalid presentation table")
		}
		for _, h := range node.Headers {
			if strings.TrimSpace(h) == "" || utf8.RuneCountInString(h) > 80 {
				return errors.New("invalid table header")
			}
		}
		for _, row := range node.Rows {
			if len(row) != len(node.Headers) {
				return errors.New("invalid table row")
			}
			for _, cell := range row {
				if utf8.RuneCountInString(cell) > 240 {
					return errors.New("table cell is too long")
				}
			}
		}
	case "actions", "choice_cards", "follow_up_strip":
		minimum, maximum := 1, 4
		switch node.Type {
		case "choice_cards":
			minimum, maximum = 2, 5
		case "follow_up_strip":
			minimum, maximum = 2, 3
		}
		if (version == Version && node.Type != "actions") || len(node.Actions) < minimum || len(node.Actions) > maximum {
			return errors.New("invalid presentation actions")
		}
		seen := map[string]bool{}
		for i := range node.Actions {
			a := &node.Actions[i]
			if !safeID.MatchString(a.ID) || seen[a.ID] || strings.TrimSpace(a.Label) == "" || utf8.RuneCountInString(a.Label) > 60 || a.ExpectedRevision != nil && *a.ExpectedRevision < 0 {
				return errors.New("invalid presentation action")
			}
			seen[a.ID] = true
			if node.Type != "actions" && a.Effect.Type != "insert_draft" {
				return errors.New("choices and follow-ups must fill a draft")
			}
			if err := ValidateEffect(&a.Effect, node.Type); err != nil {
				return err
			}
		}
	default:
		return errors.New("unsupported presentation node")
	}
	if !isContainer && len(node.Children) != 0 {
		return errors.New("children are not allowed on this node")
	}
	for i := range node.Children {
		if err := validateNode(&node.Children[i], depth+1, budget, count, version); err != nil {
			return err
		}
	}
	return nil
}

// Normalize snaps calculator defaults onto the grid their range input can actually
// reach: min + k*step for an integer k <= floor((max-min)/step). A default inside
// [min,max] can still be unreachable (min 0, max 10, step 6 reaches only 0 and 6);
// the browser then settles the handle on one number while the label and the formula
// would still use the unreachable default. Same rule as the client's snapToStep.
func Normalize(view *View) {
	if view == nil {
		return
	}
	normalizeNode(&view.Root)
}

func normalizeNode(node *Node) {
	if node == nil {
		return
	}
	if node.Type == "calc_interactive" {
		for i := range node.Sliders {
			node.Sliders[i].Default = snapSlider(node.Sliders[i])
		}
	}
	for i := range node.Children {
		normalizeNode(&node.Children[i])
	}
	for i := range node.Actions {
		Normalize(node.Actions[i].Effect.View)
	}
}

func snapSlider(slider Slider) float64 {
	step := slider.Step
	if step <= 0 {
		step = 1
	}
	span := slider.Max - slider.Min
	if span <= 0 {
		return slider.Default
	}
	last := math.Floor(span/step + 1e-9)
	index := math.Round((slider.Default - slider.Min) / step)
	if index < 0 {
		index = 0
	}
	if index > last {
		index = last
	}
	value := slider.Min + index*step
	// Binary floats put 3 * 0.1 at 0.30000000000000004; keep twelve significant
	// digits so the stored default is the number the slider shows.
	if rounded, err := strconv.ParseFloat(strconv.FormatFloat(value, 'g', 12, 64), 64); err == nil {
		return rounded
	}
	return value
}

func validCalculator(node *Node) bool {
	expected := map[string]int{"linear_budget": 2, "compound_growth": 3, "quota_matrix": 3}
	if count := expected[node.Formula]; count == 0 || len(node.Sliders) != count {
		return false
	}
	for i, slider := range node.Sliders {
		if strings.TrimSpace(slider.Label) == "" || len(slider.Label) > 120 || len(slider.Unit) > 40 ||
			slider.Min < 0 || slider.Max > 1e9 || slider.Max <= slider.Min || slider.Step <= 0 ||
			slider.Step > slider.Max-slider.Min || slider.Default < slider.Min || slider.Default > slider.Max {
			return false
		}
		if node.Formula == "compound_growth" && i > 0 && slider.Max > 100 {
			return false
		}
	}
	return true
}

func ValidateEffect(effect *Effect, _ string) error {
	if effect == nil || effect.OperationID != "" && !safeID.MatchString(effect.OperationID) {
		return errors.New("invalid presentation effect")
	}
	switch effect.Type {
	case "insert_draft", "copy", "toast":
		if strings.TrimSpace(effect.Text) == "" || utf8.RuneCountInString(effect.Text) > 4000 {
			return errors.New("invalid text effect")
		}
	case "open_https":
		u, err := url.Parse(effect.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return errors.New("invalid HTTPS effect")
		}
	case "refresh":
	case "replace_view":
		if effect.View == nil || Validate(effect.View) != nil {
			return errors.New("invalid replacement view")
		}
	case "patch_view":
		if len(effect.Patch) == 0 || len(effect.Patch) > 8<<10 || !json.Valid(effect.Patch) {
			return errors.New("invalid view patch")
		}
		var patch struct {
			Revision int  `json:"revision"`
			Root     Node `json:"root"`
		}
		var keys map[string]json.RawMessage
		if json.Unmarshal(effect.Patch, &keys) != nil || len(keys) != 2 || keys["revision"] == nil || keys["root"] == nil || json.Unmarshal(effect.Patch, &patch) != nil || patch.Revision < 1 {
			return errors.New("invalid view patch")
		}
		count := 0
		if validateNode(&patch.Root, 1, budgets[Panel], &count, CompositionVersion) != nil {
			return errors.New("invalid view patch")
		}
	default:
		return errors.New("unsupported presentation effect")
	}
	return nil
}
