package api

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"chat-agent/internal/probe"
)

type modelMeasurements struct {
	Model    string      `json:"model"`
	Calls    int         `json:"calls"`
	Usage    probe.Usage `json:"usage"`
	TTFTMS   int64       `json:"ttft_ms"`
	DecodeMS int64       `json:"decode_ms"`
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
	cutoff := time.Now().AddDate(0, 0, -days)
	for _, entry := range entries {
		if r.Context().Err() != nil {
			return
		}
		items, _, err := s.turns.List(entry.ID)
		if err != nil {
			continue
		}
		for _, turn := range items {
			if turn.CreatedAt.Before(cutoff) || turn.Stats.Steps == 0 ||
				(turn.BatchID != "" && turn.BatchID != turn.ID) {
				continue
			}
			model := turn.Model
			if model == "" {
				model = "未记录模型"
			}
			measurements := byModel[model]
			if measurements == nil {
				measurements = &modelMeasurements{Model: model}
				byModel[model] = measurements
			}
			measurements.Calls += turn.Stats.Steps
			measurements.Usage.Add(turn.Stats.Usage)
			measurements.TTFTMS += turn.Stats.TTFTMS
			measurements.DecodeMS += turn.Stats.DecodeMS
		}
	}
	items := make([]*modelMeasurements, 0, len(byModel))
	for _, item := range byModel {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Model < items[j].Model })
	writeJSON(w, 200, items)
}
