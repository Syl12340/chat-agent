package api

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
)

type modelMeasurements struct {
	Model    string      `json:"model"`
	Calls    int         `json:"calls"`
	Usage    probe.Usage `json:"usage"`
	TTFTMS   int64       `json:"ttft_ms"`
	DecodeMS int64       `json:"decode_ms"`
}

// accumulate folds one measured call into the row for the model that served it.
func accumulate(byModel map[string]*modelMeasurements, model string, calls int, usage probe.Usage, ttft, decode int64) {
	if calls == 0 && usage == (probe.Usage{}) {
		return
	}
	if model == "" {
		model = "未记录模型"
	}
	row := byModel[model]
	if row == nil {
		row = &modelMeasurements{Model: model}
		byModel[model] = row
	}
	row.Calls += calls
	row.Usage.Add(usage)
	row.TTFTMS += ttft
	row.DecodeMS += decode
}

// splitModelUsage attributes one turn to the models that actually served it.
//
// A turn that failed a step over to the fallback model carries that step in a row
// of its own, so the total is not handed to the model the person picked. The rows
// are a split of the total, so what is left after removing them belongs to the
// requested model; a turn that failed over on its very first step leaves nothing
// there and gets no row.
func splitModelUsage(byModel map[string]*modelMeasurements, turn turns.Turn) {
	stats := turn.Stats
	calls, usage := stats.Steps, stats.Usage
	ttft, decode := stats.TTFTMS, stats.DecodeMS
	for _, row := range stats.Fallbacks {
		calls -= row.Steps
		usage.Sub(row.Usage)
		ttft -= row.TTFTMS
		decode -= row.DecodeMS
		accumulate(byModel, row.Model, row.Steps, row.Usage, row.TTFTMS, row.DecodeMS)
	}
	accumulate(byModel, turn.Model, max(0, calls), usage, max(0, ttft), max(0, decode))
}

func (s *Server) modelUsage(w http.ResponseWriter, r *http.Request) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || (days != 1 && days != 7) {
		fail(w, 400, "查询范围须为最近 1 天或 7 天")
		return
	}
	entries, err := s.runtime.Entries()
	if err != nil {
		fail(w, 503, "暂时无法读取用量")
		return
	}
	byModel := make(map[string]*modelMeasurements)
	skipped := 0
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	for _, entry := range entries {
		if r.Context().Err() != nil {
			return
		}
		items, err := s.turns.UsageSince(entry.ID, cutoff)
		if err != nil {
			skipped++
			continue
		}
		for _, turn := range items {
			splitModelUsage(byModel, turn)
		}
	}
	if skipped > 0 {
		if skipped == len(entries) {
			fail(w, 503, "暂时无法读取用量")
			return
		}
		w.Header().Set("X-Chat-Agent-Usage-Skipped", strconv.Itoa(skipped))
	}
	items := make([]*modelMeasurements, 0, len(byModel))
	for _, item := range byModel {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Model < items[j].Model })
	writeJSON(w, 200, items)
}
