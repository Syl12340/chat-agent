package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	channelstore "chat-agent/internal/channel"
	"chat-agent/internal/interactive"
	"chat-agent/internal/media"
	"chat-agent/internal/probe"
	"chat-agent/internal/runlog"
	"chat-agent/internal/storage"
	"chat-agent/internal/turns"
)

const (
	turnMergeDebounce = 650 * time.Millisecond
	turnMergeMaxWait  = 1800 * time.Millisecond

	// An IM conversation is not a chat box. People there type one thought across
	// two or three messages seconds apart, and those belong in one answer, so the
	// window has to outlast that habit. The web UI keeps the short window above:
	// the person already finished typing before pressing send, and making every
	// web reply wait five seconds would be a regression, not a character.
	channelMergeDebounce = 1800 * time.Millisecond
	channelMergeMaxWait  = 5000 * time.Millisecond
)

// mergeWindowFor picks the aggregation window for a session's first queued turn.
// Channel turns wait longer because the person there is usually still typing when
// the first message arrives; a web turn keeps the short window, because the person
// had already finished before pressing send.
func (s *Server) mergeWindowFor(id string) (time.Duration, time.Duration) {
	items, _, err := s.turns.List(id)
	if err == nil {
		for i := range items {
			if items[i].Status != "queued" {
				continue
			}
			if !s.coalesceChannelTurn(items[i].Origin) {
				return 0, 0
			}
			return mergeWindowForOrigin(items[i].Origin)
		}
	}
	return turnMergeDebounce, turnMergeMaxWait
}

func (s *Server) coalesceChannelTurn(origin turns.TurnOrigin) bool {
	if origin.Kind != "channel" || origin.Platform != "onebot-v11" || s.onebot == nil {
		return true
	}
	return s.onebot.bionic.Get(channelstore.BionicScope{
		Platform: origin.Platform, AccountID: origin.AccountID,
		ConversationKind: origin.ConversationKind, ConversationID: origin.ConversationID,
	}).Coalesce
}

// mergeWindowForOrigin is the whole audience rule, kept separate so it can be
// tested without a running server.
func mergeWindowForOrigin(origin turns.TurnOrigin) (time.Duration, time.Duration) {
	if origin.Kind == "channel" {
		return channelMergeDebounce, channelMergeMaxWait
	}
	return turnMergeDebounce, turnMergeMaxWait
}

func waitTurnMergeWindow(ctx context.Context, arrival <-chan struct{}, debounce, maxWait time.Duration) bool {
	deadline := time.Now().Add(maxWait)
	timer := time.NewTimer(debounce)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-arrival:
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return true
			}
			next := min(debounce, remaining)
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(next)
		}
	}
}

func (s *Server) getTurnReceipt(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.get(w, r); !ok {
		return
	}
	turn, err := s.turns.Get(r.PathValue("id"), r.PathValue("request"))
	if err != nil {
		turnFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"id": turn.ID, "status": turn.Status})
}

func turnFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, turns.ErrConflict):
		fail(w, 409, "消息标识已使用或状态已变化，请刷新查看")
	case errors.Is(err, turns.ErrLimit):
		fail(w, 429, "待发送消息过多或会话已达上限，请稍后发送或新建会话")
	case errors.Is(err, turns.ErrNotFound):
		fail(w, 404, "消息不存在")
	default:
		fail(w, 503, "消息队列暂时不可用，请保留消息并稍后重试")
	}
}
func (s *Server) enqueueTurn(w http.ResponseWriter, r *http.Request) {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	var input struct {
		RequestID       string   `json:"request_id"`
		Content         string   `json:"content"`
		Mode            string   `json:"mode"`
		Model           string   `json:"model"`
		Thinking        string   `json:"thinking"`
		ImageIDs        []string `json:"image_ids"`
		Supplement      bool     `json:"supplement"`
		RegenerateFrom  string   `json:"regenerate_from"`
		SourceMessageID string   `json:"source_message_id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	var extra any
	if d.Decode(&input) != nil || d.Decode(&extra) != io.EOF || len(input.ImageIDs) > 3 {
		fail(w, 400, "消息标识、内容或交流方式无效")
		return
	}
	sess, ok := s.get(w, r)
	if !ok {
		return
	}
	var source *regeneration
	if input.RegenerateFrom != "" || input.SourceMessageID != "" {
		if !strings.HasPrefix(input.RequestID, regeneratePrefix) || input.Content != "" || len(input.ImageIDs) != 0 || input.Supplement || input.Mode != "" && input.Mode != "auto" {
			fail(w, 400, "重新生成只能引用原问题")
			return
		}
		source = &regeneration{root: input.RegenerateFrom, anchor: input.SourceMessageID}
		var err error
		input.Content, input.ImageIDs, err = s.originalQuestion(r.PathValue("id"), sess.Messages(), source)
		if err == nil {
			if floor, e := s.uiContextFloor(sess, r.PathValue("id")); e != nil || source.start < floor {
				err = errStaleQuestion
			}
		}
		if err != nil {
			fail(w, 409, err.Error())
			return
		}
	}
	images := []media.Image{}
	seen := map[string]bool{}
	for _, imageID := range input.ImageIDs {
		if seen[imageID] {
			fail(w, 400, "同一张图片不能在一条消息中重复提交")
			return
		}
		seen[imageID] = true
		image, _, err := s.images.Get(sess.RoleID(), r.PathValue("id"), imageID)
		if err != nil {
			imageFailure(w, err)
			return
		}
		if source != nil && source.hashes[imageID] != "" && image.SHA256 != source.hashes[imageID] {
			fail(w, 409, "原图已改变，请重新选择图片")
			return
		}
		images = append(images, image)
	}
	id := r.PathValue("id")
	turn, duplicate, err := s.SubmitTurn(r.Context(), TurnSubmission{SessionID: id, RequestID: input.RequestID, Content: input.Content, Mode: input.Mode, Model: input.Model, Thinking: input.Thinking, Images: images, Supplement: input.Supplement, regenerate: source})
	if err != nil {
		turnSubmissionFailure(w, err)
		return
	}
	code := http.StatusAccepted
	if duplicate {
		code = 200
	}
	writeJSON(w, code, turn)
}
func (s *Server) listTurns(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.get(w, r); !ok {
		return
	}
	items, paused, err := s.turns.List(r.PathValue("id"))
	if err != nil {
		turnFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "paused": paused, "protocol_version": remoteProtocolVersion, "generation": s.transportGeneration, "resync": s.transportResync(r)})
}
func (s *Server) resumeTurns(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.get(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		fail(w, 503, "服务正在关闭")
		return
	}
	if s.runs[id] != nil {
		fail(w, 409, "会话正在运行")
		return
	}
	if !s.canStartLocked() {
		fail(w, 429, "同时生成的会话过多")
		return
	}
	if err := s.turns.Pause(id, false); err != nil {
		turnFailure(w, err)
		return
	}
	s.startTurnWorkerLocked(id, sess)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// taskContracts answers with the four-level view of every turn in a session, so a
// page can render task state from one source instead of deriving it per message.
func (s *Server) taskContracts(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.get(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	items, _, err := s.turns.List(id)
	if err != nil {
		turnFailure(w, err)
		return
	}
	out := make([]turns.Task, 0, len(items))
	for _, turn := range items {
		out = append(out, turns.ContractOf(id, turn))
	}
	writeJSON(w, 200, out)
}

// taskContract answers with the four-level view of one turn, so a caller does not
// have to reconstruct task state from turn fields and tool events itself.
func (s *Server) taskContract(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.get(w, r); !ok {
		return
	}
	id := r.PathValue("id")
	items, _, err := s.turns.List(id)
	if err != nil {
		turnFailure(w, err)
		return
	}
	for _, turn := range items {
		if turn.ID == r.PathValue("turn") {
			writeJSON(w, 200, turns.ContractOf(id, turn))
			return
		}
	}
	fail(w, http.StatusNotFound, "没有这个任务")
}

func (s *Server) withdrawTurn(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.get(w, r)
	if !ok {
		return
	}
	// ?purge=1 physically removes the turn instead of marking it withdrawn.
	if r.URL.Query().Get("purge") == "1" {
		s.purgeTurn(w, r, sess)
		return
	}
	if err := s.turns.Withdraw(r.PathValue("id"), r.PathValue("request")); err != nil {
		turnFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// Limit only the duplicate preview. The complete response stays in history.
func previewTail(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	const marker = "… 仅显示最近内容 …\n"
	return marker + strings.ToValidUTF8(value[len(value)-limit+len(marker):], "")
}

// Called with s.mu held. A worker slot includes the short aggregation window.
func (s *Server) startTurnWorkerLocked(id string, sess *probe.Session) {
	if s.runs[id] != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.workCtx)
	debounce, maxWait := s.mergeWindowFor(id)
	state := &runState{cancel: cancel, done: make(chan struct{}), queued: true, arrival: make(chan struct{}, 1), debounce: debounce, maxWait: maxWait}
	s.runs[id] = state
	s.workWG.Add(1)
	go func() {
		var openRecorder *runlog.Recorder
		defer s.workWG.Done()
		defer s.releaseRun(id, state)
		defer cancel()
		defer func() {
			if value := recover(); value != nil {
				log.Printf("turn worker panic session=%q type=%T\n%s", id, value, debug.Stack())
				cancel()
				if openRecorder != nil {
					_ = openRecorder.Close()
				}
				if err := s.turns.InterruptRunning(id, "运行时异常，已暂停队列。外部操作结果需要核对。", len(sess.Messages())); err != nil {
					log.Printf("failed to settle crashed turn session=%q: %v", id, err)
					_ = s.turns.Pause(id, true)
				}
			}
		}()
		for {
			if !waitTurnMergeWindow(ctx, state.arrival, state.debounce, state.maxWait) {
				return
			}
			// Close the aggregation window and select its durable batch while holding
			// the admission mutex. A sender arriving after this point cannot race into
			// the batch after being told it was queued for the next turn.
			batch, err := func() ([]turns.Turn, error) {
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.runs[id] == state {
					state.queued = false
				}
				return s.turns.Begin(id, len(sess.Messages()), func(t turns.Turn) bool {
					_, reserved, _ := interactive.ParseResponse(t.Content)
					return !reserved && !strings.HasPrefix(t.ID, recoveryRequestPrefix) && !strings.HasPrefix(t.ID, regeneratePrefix) && s.coalesceChannelTurn(t.Origin)
				})
			}()
			if err != nil {
				_ = s.turns.Pause(id, true)
				return
			}
			if len(batch) == 0 {
				s.mu.Lock()
				more, paused, e := s.turns.HasQueued(id)
				if e != nil || !more || paused {
					s.mu.Unlock()
					return
				}
				state.queued = true
				s.mu.Unlock()
				continue
			}
			root := batch[0].ID
			if s.checkTurnIdentity(batch[0]) != nil {
				if err := s.rejectStaleBatch(id, batch); err != nil {
					log.Printf("reject stale channel batch: %v", err)
					_ = s.turns.Pause(id, true)
					return
				}
				continue
			}
			inputs := []probe.Message{}
			query := []string{}
			for _, t := range batch {
				inputs = append(inputs, probe.Message{Role: "user", Content: t.Content, Images: t.Images})
				query = append(query, t.Content)
			}
			choice, selectionErr := s.selectChat(batch[0].Model, batch[0].Thinking)
			var agent *probe.Agent
			var recorder *runlog.Recorder
			// Recheck a queued answer before building an agent or appending a
			// user message: context may have changed while the queue was paused.
			for _, t := range batch {
				response, _, parseErr := interactive.ParseResponse(t.Content)
				if parseErr != nil {
					err = parseErr
					break
				}
				if response != nil {
					if err = s.validateUIResponse(sess, id, response); err != nil {
						break
					}
				}
			}
			if err == nil {
				recorder, err = runlog.Open(s.runtime.Root(), runlog.Scope{SessionID: id, RoleID: sess.RoleID(), RequestID: root})
				openRecorder = recorder
			}
			if err == nil {
				agent, err = s.agentForTurn(sess, query, id, func(c *probe.Config) {
					c.ContinuousRun = true
					c.ParkReceipt = s.parkReceipt(id, state)
					c.ReplyOnly = strings.HasPrefix(root, regeneratePrefix)
					c.RequeueSupplement = func(rid string) error { return s.turns.UnmarkSupplement(id, rid) }
					if batch[0].Origin.ConversationKind == "private" {
						c.CheckRun = func() error { return s.checkTurnIdentity(batch[0]) }
						c.Guards = append(append([]probe.ToolGuard(nil), c.Guards...), func(context.Context, probe.ToolExecution) error { return s.checkTurnIdentity(batch[0]) })
					}
					s.applyChatSelection(c, choice)
					c.RequestID = root
					c.Recorder = recorder
					c.InteractiveApproval = batch[0].Origin.Kind == "" && !s.publicChannelSession(id)
					if strings.HasPrefix(root, recoveryRequestPrefix) {
						c.UntrustedInput = true
						if point, pointErr := s.readTurnCheckpoint(id); pointErr == nil && recoveryID(point.RequestID) == root {
							c.ResumePlan = point.Plan
						}
					}
					for _, item := range batch {
						if item.Origin.Kind == "channel" && strings.Contains(item.Content, qqAttachmentReceiptLabel) {
							c.UntrustedInput = true
						}
					}
				})
				if err != nil {
					// Assembly failures (role, memory, tools) look identical from
					// the queue, so the operator gets the reason here.
					log.Printf("turn agent unavailable: %v", err)
				}
				if agent != nil {
					s.mu.Lock()
					if s.runs[id] == state {
						state.agent = agent
					}
					s.mu.Unlock()
				}
			}
			if selectionErr != nil {
				err = selectionErr
			}
			var text, reasoning strings.Builder
			var lastPreview time.Time
			var previewKind probe.EventType
			events := []turns.ToolEvent{}
			// What the turn has cost so far. It is accumulated from the events the
			// runtime reports and written on every checkpoint, so a long turn shows a
			// running total instead of only a figure at the end.
			stats := turns.TurnStats{}
			var toolStarted time.Time
			progressErr := error(nil)
			if err == nil {
				err = probe.RunMessages(ctx, agent, s.chatTimeout(choice), inputs, func(ev probe.Event) {
					switch ev.Type {
					case probe.EventThinking:
						if reasoning.Len() != 0 {
							reasoning.WriteString("\n\n")
						}
					case probe.EventReasoningDelta:
						reasoning.WriteString(ev.Text)
						if reasoning.Len() > 1<<20 {
							tail := previewTail(reasoning.String(), 768<<10)
							reasoning.Reset()
							reasoning.WriteString(tail)
						}
					case probe.EventTextDelta:
						text.WriteString(ev.Text)
					case probe.EventToolCallStart:
						toolStarted = time.Now()
						events = append(events, startToolView(ev))
					case probe.EventToolOutputDelta:
						if last := len(events) - 1; last >= 0 && ev.ToolOutput != nil && ev.ToolOutput.CallID == events[last].ID {
							event := &events[last]
							if len(event.Output) < 16<<10 {
								chunk := ev.ToolOutput.Chunk
								if ev.ToolOutput.Stream == "stderr" {
									chunk = "[stderr] " + chunk
								}
								event.Output += strings.ToValidUTF8(chunk[:min(len(chunk), (16<<10)-len(event.Output))], "")
							}
						}
					case probe.EventToolResult:
						if last := len(events) - 1; last >= 0 && events[last].ID == ev.ToolCall.ID {
							finishToolView(&events[last], ev.Result, time.Since(toolStarted))
						}
					case probe.EventUsage:
						// One model call finished. Its cost and its generating time are
						// separate facts and both are needed: tokens alone cannot explain
						// whether a turn was long because it wrote a lot or because it
						// waited a lot.
						if ev.Usage != nil {
							timing := probe.CallTiming{}
							if ev.Timing != nil {
								timing = *ev.Timing
							}
							// WireModel is the name the provider was actually asked
							// for; Model can be a display alias for the same route,
							// and comparing against the alias would read every
							// normal step as a failover.
							stats = stats.StepServed(choice.WireModel, ev.Model, *ev.Usage, timing)
							for _, model := range s.chatModels() {
								if model.ID == choice.Model {
									stats.ContextWindow = model.ContextWindow
									break
								}
							}
						}
					case probe.EventCheckpoint:
						checkpoint := turnCheckpoint{RequestID: root, Step: ev.Step, HistoryEnd: ev.HistoryIndex, Plan: ev.TaskPlan}
						data, _ := json.Marshal(checkpoint)
						if err := storage.ReplaceDurable(filepath.Join(s.runtime.Root(), id, "turn-checkpoint.json"), data); err != nil {
							progressErr = err
							cancel()
						}
					case probe.EventRunState:
						if ev.RunState != nil {
							checkpoint := turnRunState{RequestID: root, Checkpoint: *ev.RunState}
							data, _ := json.Marshal(checkpoint)
							if err := storage.ReplaceDurable(filepath.Join(s.runtime.Root(), id, "turn-state.json"), data); err != nil {
								progressErr = err
								cancel()
							}
						}
					}
					if progressErr == nil {
						// Coalesce token deltas, never approval or checkpoint events.
						if (ev.Type == probe.EventReasoningDelta || ev.Type == probe.EventTextDelta || ev.Type == probe.EventToolOutputDelta) && previewKind == ev.Type && time.Since(lastPreview) < 100*time.Millisecond {
							return
						}
						lastPreview, previewKind = time.Now(), ev.Type
						progressErr = s.turns.ProgressWithReasoning(id, root, previewTail(text.String(), 4<<20), previewTail(reasoning.String(), 1<<20), stats, events)
						if progressErr != nil {
							cancel()
						}
					}
				})
			}
			s.mu.Lock()
			state.agent = nil
			s.mu.Unlock()
			if recorder != nil {
				if closeErr := recorder.Close(); closeErr != nil {
					err = errors.Join(err, closeErr)
				}
				openRecorder = nil
			}
			status, message := "completed", ""
			if err != nil || progressErr != nil {
				status = "failed"
				failure := err
				if progressErr != nil {
					failure = progressErr
				}
				code, detail := generationFailure(failure)
				if progressErr != nil {
					code, detail = "progress_save", "生成进度保存失败，请查看已保存记录；没有自动重试。"
				}
				message = detail
				if progressErr == nil && (errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled)) {
					status = "canceled"
					message = "已停止；排队消息保留，点击继续才会再次调用模型。"
				}
				if s.workCtx.Err() != nil {
					status = "interrupted"
					message = "服务曾中断；没有自动重试模型或工具。"
				}
				if status == "failed" {
					log.Printf("chat turn failed: category=%s", code)
				}
			}
			if status == "completed" {
				// A reply is not the same thing as the work having happened. When
				// attempts to change something outside the transcript failed, the
				// reply must not read as a finished job - the model said it did the
				// thing, but the evidence in this turn says otherwise.
				if failures := failedSideEffects(events); failures > 0 {
					message = fmt.Sprintf("本轮有 %d 个操作失败，结果可能不完整。", failures)
				}
			}
			// The turn is about to be recorded as finished, so the transcript it points at
			// has to be on disk first. Without this the record can claim a turn completed
			// while the history that turn produced is still queued in the writer.
			//
			// The wait gets its own bounded context: the model context is already
			// cancelled by the time we get here, and a settlement path must not inherit a
			// cancellation that says nothing about the disk.
			barrierCtx, barrierCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			barrierErr := sess.Barrier(barrierCtx)
			barrierCancel()
			if barrierErr != nil {
				// Reporting "completed" here would mean telling the person the turn is
				// saved when it is not confirmed. The turn stays recoverable instead.
				log.Printf("turn history was not confirmed durable: %v", barrierErr)
				if status == "completed" {
					status = "interrupted"
					message = "这次回复已生成，但历史未能确认写入磁盘；重启后可能不完整。"
				}
			}
			if finishErr := s.turns.FinishWithReasoning(id, root, status, text.String(), previewTail(reasoning.String(), 1<<20), message, len(sess.Messages()), stats, events); finishErr != nil {
				log.Printf("failed to settle turn session=%q: %v", id, finishErr)
				if err := s.turns.InterruptRunning(id, "生成结果未能完整保存，已暂停队列。", len(sess.Messages())); err != nil {
					_ = s.turns.Pause(id, true)
				}
				return
			}
			if status != "completed" {
				// The queue is not replayed into a failed turn: a provider outage or a
				// rejected tool schema would fail the next message the same way, and
				// running them one after another turns one failure into a pile of them.
				// Pausing is what the queue already expects — but it has to actually
				// happen here, because messages that arrived while this turn was running
				// are waiting for a worker that is about to exit. Without it the
				// conversation stays queued forever with nothing running.
				if pauseErr := s.turns.Pause(id, true); pauseErr != nil {
					log.Printf("chat turn pause after failure failed")
				}
				return
			}
			if observer := s.turnObserver; observer != nil {
				requestIDs := make([]string, 0, len(batch))
				for _, turn := range batch {
					requestIDs = append(requestIDs, turn.ID)
				}
				if observeErr := observer.TurnCompleted(ctx, TurnCompletion{SessionID: id, RequestID: root, RequestIDs: requestIDs, Text: text.String(), Origin: batch[0].Origin, CompletedAt: time.Now().UTC()}); observeErr != nil {
					log.Printf("turn completion observer failed")
					_ = s.turns.Pause(id, true)
					return
				}
			}
			// Serialize exit with enqueues: a newly accepted message cannot lose its worker.
			s.mu.Lock()
			more, paused, e := s.turns.HasQueued(id)
			if e != nil || !more || paused {
				s.mu.Unlock()
				return
			}
			// Open a fresh short merge window for messages that accumulated while
			// the previous provider call was running. They remain a separate turn.
			state.queued = true
			state.debounce, state.maxWait = s.mergeWindowFor(id)
			s.mu.Unlock()
		}
	}()
}

// Caller holds s.mu. A chat tool may explicitly allow its own current run;
// panel mutations and all other running conversations remain blocked.
// sideEffecting names the tools that change something outside the transcript.
// A reply claiming the work is done carries no weight when these failed: the only
// evidence that something happened is that the tool reported success.
var sideEffecting = map[string]bool{
	"workspace_write":  true,
	"workspace_shell":  true,
	"local_workspace":  true,
	"image_generate":   true,
	"image_cancel":     true,
	"server_action":    true,
	"reminder_add":     true,
	"reminder_cancel":  true,
	"todo_add":         true,
	"todo_complete":    true,
	"memory_write":     true,
	"knowledge_manage": true,
}

// failedSideEffects counts side-effecting tool calls that reported an error.
// Read-only tools are ignored: a failed search leaves nothing to be wrong about.
func failedSideEffects(events []turns.ToolEvent) int {
	failed := 0
	for _, event := range events {
		if sideEffecting[event.Name] && strings.TrimSpace(event.Error) != "" {
			failed++
		}
	}
	return failed
}

func (s *Server) roleContextCuts(role string, currentRun ...string) (map[string]int, error) {
	cuts := map[string]int{}
	entries, err := s.runtime.Entries()
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.RoleID != role {
			continue
		}
		id := entry.ID
		sess := s.sessions[id]
		if sess == nil {
			historyPath, pathErr := s.runtime.HistoryPath(id)
			if pathErr != nil {
				return nil, pathErr
			}
			sess, err = probe.OpenRuntimeSession(historyPath)
			if err != nil {
				return nil, err
			}
			s.sessions[id] = sess
		}
		if sess.RoleID() == role {
			if s.runs[id] != nil && (len(currentRun) != 1 || currentRun[0] != id) {
				return nil, errors.New("role conversation is running")
			}
			cuts[id] = len(sess.Messages())
		}
	}
	return cuts, nil
}
