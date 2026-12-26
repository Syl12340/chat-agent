package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"chat-agent/internal/execplane"
	"chat-agent/internal/localagent"
	"chat-agent/internal/probe"
	"chat-agent/internal/storage"
)

// LocalAgentConfig registers the Windows execution endpoints the host will accept.
//
// Devices are configured rather than registered at runtime: an endpoint that runs
// commands on a person's machine should be something an operator wrote down, not
// something that announced itself and was approved by a model.
type LocalAgentConfig struct {
	// Devices maps a device ID to its bearer token.
	Devices map[string]string
	// DefaultDevice receives tasks from the model when the tool does not name one.
	DefaultDevice string
	// Wait bounds how long a tool call blocks for a receipt.
	Wait time.Duration
}

// ParseLocalAgentDevices reads "id:token,id2:token2" into a map.
func ParseLocalAgentDevices(raw string) map[string]string {
	devices := map[string]string{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		id, token, ok := strings.Cut(entry, ":")
		if !ok || strings.TrimSpace(id) == "" || strings.TrimSpace(token) == "" {
			continue
		}
		devices[strings.TrimSpace(id)] = strings.TrimSpace(token)
	}
	return devices
}

// localPending is one task waiting for an execution endpoint.
type localPending struct {
	task    localagent.Task
	device  string
	waiting chan localagent.Receipt
	// expiresAt is when the host stops handing this task out. An endpoint that
	// claims a task and dies must not leave it queued forever.
	expiresAt      time.Time
	claimedAt      *time.Time
	disconnectedAt time.Time
	canceled       bool
	cancelReason   string
	streamed       bool
	output         chan localagent.StreamFrame
	outputBytes    int
}

type localDeviceState struct {
	DeviceID     string    `json:"device_id"`
	Configured   bool      `json:"configured"`
	Online       bool      `json:"online"`
	LastSeen     time.Time `json:"last_seen,omitempty"`
	Capabilities []string  `json:"capabilities,omitempty"`
	Actions      []string  `json:"actions,omitempty"`
}

type localOperationFile struct {
	Name        string `json:"name"`
	MediaType   string `json:"media_type"`
	Bytes       int64  `json:"bytes"`
	SHA256      string `json:"sha256"`
	DownloadURL string `json:"download_url"`
}

type localOperationView struct {
	OperationID string `json:"operation_id"`
	DeviceID    string `json:"device_id"`
	RequestSHA  string `json:"request_sha256,omitempty"`
	Kind        string `json:"kind"`
	Target      string `json:"target,omitempty"`
	Status      string `json:"status"`
	Output      string `json:"output,omitempty"`
	Error       string `json:"error,omitempty"`
	Artifacts   int    `json:"artifacts,omitempty"`
	// ArtifactsPending counts attachments the endpoint reported done but has
	// not delivered yet; they are retried without re-running the command.
	ArtifactsPending int                  `json:"artifacts_pending,omitempty"`
	Files            []localOperationFile `json:"files,omitempty"`
	CreatedAt        time.Time            `json:"created_at"`
	ClaimedAt        *time.Time           `json:"claimed_at,omitempty"`
	CompletedAt      *time.Time           `json:"completed_at,omitempty"`
	RetainUntil      time.Time            `json:"retain_until"`
}

type localQueueState struct {
	Version    int                  `json:"version"`
	Operations []localOperationView `json:"operations"`
	Tasks      []localagent.Task    `json:"tasks,omitempty"`
	Receipts   []localagent.Receipt `json:"receipts,omitempty"`
}

// localQueue holds tasks between the model and an execution endpoint.
//
// Live tasks stay in memory: restoring them would replay work nobody is waiting
// for. A bounded operation index is persisted for status/history only; unfinished
// entries become interrupted after restart and are never handed out again.
type localQueue struct {
	mu         sync.Mutex
	pending    map[string][]*localPending
	inflight   map[string]*localPending
	receipts   map[string]localagent.Receipt
	order      []string
	devices    map[string]localDeviceState
	operations map[string]localOperationView
	tasks      map[string]localagent.Task
	canceled   map[string]bool
	streams    map[string]chan struct{}
	statePath  string
	loadErr    error
}

func newLocalQueue(paths ...string) *localQueue {
	q := &localQueue{
		pending:    map[string][]*localPending{},
		inflight:   map[string]*localPending{},
		receipts:   map[string]localagent.Receipt{},
		devices:    map[string]localDeviceState{},
		operations: map[string]localOperationView{},
		tasks:      map[string]localagent.Task{},
		canceled:   map[string]bool{},
		streams:    map[string]chan struct{}{},
	}
	if len(paths) > 0 && paths[0] != "" {
		q.statePath = paths[0]
		state, err := loadLocalQueue(q.statePath)
		if err != nil {
			log.Printf("local agent operation index unavailable; refusing new work: %v", err)
			q.loadErr = errors.New("电脑作业索引读取失败，已保留原文件并暂停派发，请检查后重启")
			return q
		}
		saved, receipts, tasks := state.Operations, state.Receipts, state.Tasks
		if len(saved) > 0 || len(receipts) > 0 {
			now := time.Now().UTC()
			for _, view := range saved {
				if view.RetainUntil.IsZero() {
					view.RetainUntil = view.CreatedAt.Add(localOperationRetention)
				}
				if view.Status != "queued" && view.Status != "running" && view.Status != "cancel_requested" && now.After(view.RetainUntil) {
					q.removeArtifactDir(view.OperationID)
					continue
				}
				if view.Status == "queued" || view.Status == "running" || view.Status == "cancel_requested" {
					view.Status, view.Error, view.CompletedAt = "interrupted", "服务重启中断；任务不会自动重放", &now
					view.RetainUntil = now.Add(localOperationRetention)
				}
				q.operations[view.OperationID] = view
			}
			for _, task := range tasks {
				view, ok := q.operations[task.OperationID]
				if !ok || task.Protocol != localagent.Protocol || localTaskDigest(task) != view.RequestSHA {
					continue
				}
				q.tasks[task.OperationID] = task
			}
			sort.Slice(receipts, func(i, j int) bool { return receipts[i].CompletedAt.Before(receipts[j].CompletedAt) })
			if len(receipts) > localReceiptKeep {
				receipts = receipts[len(receipts)-localReceiptKeep:]
			}
			for _, receipt := range receipts {
				view, ok := q.operations[receipt.OperationID]
				if !ok || receipt.OperationID == "" || view.RequestSHA != "" && receipt.RequestSHA256 != view.RequestSHA {
					continue
				}
				q.receipts[receipt.OperationID] = receipt
				q.order = append(q.order, receipt.OperationID)
				view.Files = localOperationFiles(receipt)
				view.Artifacts = len(view.Files)
				q.operations[receipt.OperationID] = view
			}
			if err := q.saveLocked(); err != nil {
				q.loadErr = errors.New("电脑作业索引无法保存，请检查存储后重启")
			}
		}
	}
	return q
}

func (q *localQueue) saveLocked() error {
	if q.loadErr != nil {
		return q.loadErr
	}
	if q.statePath == "" {
		return nil
	}
	items := make([]localOperationView, 0, len(q.operations))
	var history []localOperationView
	for _, item := range q.operations {
		// A late receipt needs both the task identity and the original claim.
		// Apply the history quota only to settled, unreferenced operations.
		_, recent := q.receipts[item.OperationID]
		if recent || item.Status == "queued" || item.Status == "running" || item.Status == "cancel_requested" ||
			(item.Status == "interrupted" && item.ClaimedAt != nil) {
			items = append(items, item)
		} else {
			history = append(history, item)
		}
	}
	sort.Slice(history, func(i, j int) bool {
		if history[i].CreatedAt.Equal(history[j].CreatedAt) {
			return history[i].OperationID < history[j].OperationID
		}
		return history[i].CreatedAt.After(history[j].CreatedAt)
	})
	items = append(items, history[:min(len(history), localOperationKeep)]...)
	tasks := make([]localagent.Task, 0, len(items))
	for _, item := range items {
		if task, ok := q.tasks[item.OperationID]; ok {
			tasks = append(tasks, task)
		}
	}
	receipts := make([]localagent.Receipt, 0, len(q.order))
	for _, id := range q.order[max(0, len(q.order)-localReceiptKeep):] {
		if receipt, ok := q.receipts[id]; ok {
			receipts = append(receipts, receipt)
		}
	}
	raw, err := json.Marshal(localQueueState{Version: 3, Operations: items, Tasks: tasks, Receipts: receipts})
	if err == nil {
		err = writeLocalQueue(q.statePath, raw)
	}
	if err != nil {
		log.Printf("local agent operation state could not be saved")
	}
	return err
}

// Evict old receipt bodies only after the new index is committed. A failed
// write must not lose the oldest receipt when restoreOperation rolls back.
func (q *localQueue) trimReceiptsLocked() {
	for len(q.order) > localReceiptKeep {
		delete(q.receipts, q.order[0])
		q.order = q.order[1:]
	}
}

const (
	localOperationKeep      = 512
	localReceiptKeep        = 128
	localOperationRetention = 7 * 24 * time.Hour
)

func (q *localQueue) removeArtifactDir(operationID string) {
	if q.statePath == "" || !storage.ValidID(operationID) || !strings.HasPrefix(operationID, "op_") {
		return
	}
	_ = os.RemoveAll(filepath.Join(filepath.Dir(q.statePath), "artifacts", operationID))
}

func (q *localQueue) pruneExpiredLocked(now time.Time) {
	changed := false
	// A task waiting for a device that never claims it would otherwise stay queued
	// for good: the claim path is the only place that expired one, and an endpoint
	// that is offline never calls it.
	for device, queued := range q.pending {
		kept := queued[:0]
		for _, item := range queued {
			if !now.After(item.expiresAt) {
				kept = append(kept, item)
				continue
			}
			completed := now.UTC()
			select {
			case item.waiting <- localagent.Receipt{Protocol: localagent.Protocol, OperationID: item.task.OperationID, Status: "failed", Error: localExpiredError, CompletedAt: completed}:
			default:
			}
			if view, ok := q.operations[item.task.OperationID]; ok && (view.Status == "queued" || view.Status == "running") {
				view.Status, view.Error, view.CompletedAt = "failed", localExpiredError, &completed
				q.operations[item.task.OperationID] = view
			}
			delete(q.inflight, item.task.OperationID)
			changed = true
		}
		q.pending[device] = kept
	}
	// An accepted task can still be running after a transport failure. Never
	// replay it or claim cancellation. A matching late receipt can reconcile
	// this interrupted entry, just as it can after a server restart.
	for id, item := range q.inflight {
		if item.claimedAt == nil || q.streams[item.device] != nil {
			continue
		}
		last := *item.claimedAt
		if item.disconnectedAt.After(last) {
			last = item.disconnectedAt
		}
		if seen := q.devices[item.device].LastSeen; seen.After(last) {
			last = seen
		}
		if now.Sub(last) < localReceiptGrace {
			continue
		}
		view := q.operations[id]
		completed := now.UTC()
		view.Status, view.Error, view.CompletedAt = "interrupted", "电脑已离线，执行结果待确认，请查询原作业，勿重复提交", &completed
		view.RetainUntil = completed.Add(localOperationRetention)
		q.operations[id] = view
		delete(q.inflight, id)
		delete(q.canceled, id)
		select {
		case item.waiting <- localagent.Receipt{Protocol: localagent.Protocol, OperationID: id, Status: view.Status, Error: view.Error, CompletedAt: completed}:
		default:
		}
		changed = true
	}
	for id, view := range q.operations {
		if view.Status == "queued" || view.Status == "running" || view.Status == "cancel_requested" || view.RetainUntil.IsZero() || !now.After(view.RetainUntil) {
			continue
		}
		delete(q.operations, id)
		delete(q.tasks, id)
		delete(q.receipts, id)
		delete(q.canceled, id)
		q.removeArtifactDir(id)
		changed = true
	}
	if changed {
		kept := q.order[:0]
		for _, id := range q.order {
			if _, ok := q.receipts[id]; ok {
				kept = append(kept, id)
			}
		}
		q.order = kept
		q.saveLocked()
	}
}

const localExpiredError = "local task expired before a device claimed it"
const localReceiptGrace = 10 * time.Minute

// Expire unclaimed requests even when no dashboard or agent is polling.
func (s *Server) startLocalExpiry() {
	if len(s.config.LocalAgent.Devices) == 0 {
		return
	}
	s.workWG.Add(1)
	go func() {
		defer s.workWG.Done()
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.workCtx.Done():
				return
			case now := <-ticker.C:
				q := s.localQueue
				q.mu.Lock()
				q.pruneExpiredLocked(now)
				q.mu.Unlock()
			}
		}
	}()
}

// forgetSession drops the tasks of one conversation. The task index is keyed by
// operation rather than by session, so deleting the conversation removes nothing
// on its own and a device could still claim work for a conversation that is gone.
func (q *localQueue) forgetSession(sessionID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.forgetSessionLocked(sessionID)
}

func (q *localQueue) forgetSessionLocked(sessionID string) error {
	if sessionID == "" {
		return nil
	}
	fail := func(item *localPending) {
		select {
		case item.waiting <- localagent.Receipt{Protocol: localagent.Protocol, OperationID: item.task.OperationID, Status: "canceled", Error: "local task canceled because its conversation was deleted"}:
		default:
		}
	}
	for device, queued := range q.pending {
		kept := queued[:0]
		for _, item := range queued {
			if item.task.SessionID == sessionID {
				fail(item)
				continue
			}
			kept = append(kept, item)
		}
		q.pending[device] = kept
	}
	for id, item := range q.inflight {
		if item.task.SessionID != sessionID {
			continue
		}
		item.canceled, item.cancelReason = true, "conversation deleted"
		fail(item)
		delete(q.inflight, id)
	}
	for id, task := range q.tasks {
		if task.SessionID != sessionID {
			continue
		}
		delete(q.tasks, id)
		delete(q.operations, id)
		delete(q.receipts, id)
		delete(q.canceled, id)
		q.removeArtifactDir(id)
	}
	return q.saveLocked()
}

// enqueue records a task before any device can see it. A task the ledger could not
// record is refused instead: after a restart nothing would explain where it came
// from, so the caller must not be told it was queued.
func (q *localQueue) enqueue(task localagent.Task, device string, ttl time.Duration) (*localPending, error) {
	item := &localPending{task: task, device: device, waiting: make(chan localagent.Receipt, 1), output: make(chan localagent.StreamFrame, 64), expiresAt: time.Now().Add(ttl)}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.loadErr != nil {
		return nil, q.loadErr
	}
	queued := q.pending[device]
	previousView, hadView := q.operations[task.OperationID]
	previousTask, hadTask := q.tasks[task.OperationID]
	q.pending[device] = append(queued, item)
	target := task.Path
	if target == "" {
		target = task.Action
	}
	now := time.Now().UTC()
	q.operations[task.OperationID] = localOperationView{OperationID: task.OperationID, DeviceID: device, RequestSHA: localTaskDigest(task), Kind: task.Kind, Target: target, Status: "queued", CreatedAt: now, RetainUntil: now.Add(localOperationRetention)}
	q.tasks[task.OperationID] = task
	if err := q.saveLocked(); err != nil {
		q.pending[device] = queued
		if hadView {
			q.operations[task.OperationID] = previousView
		} else {
			delete(q.operations, task.OperationID)
		}
		if hadTask {
			q.tasks[task.OperationID] = previousTask
		} else {
			delete(q.tasks, task.OperationID)
		}
		return nil, err
	}
	q.wakeStreamLocked(device)
	return item, nil
}

func (q *localQueue) claim(device string, capabilities, actions []string) *localagent.Task {
	task, _ := q.claimTask(device, capabilities, actions, false)
	return task
}

func (q *localQueue) claimTask(device string, capabilities, actions []string, stream bool) (*localagent.Task, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	if !stream && q.streams[device] != nil {
		return nil, ""
	}
	q.pruneExpiredLocked(now)
	q.devices[device] = localDeviceState{DeviceID: device, Configured: true, Online: true, LastSeen: now.UTC(), Capabilities: append([]string(nil), capabilities...), Actions: append([]string(nil), actions...)}
	if stream {
		for _, item := range q.inflight {
			if item.device == device {
				if !item.streamed {
					return nil, ""
				}
				task := item.task
				return &task, item.cancelReason
			}
		}
	}
	queued := q.pending[device]
	if len(queued) > 0 {
		item := queued[0]
		queued = queued[1:]
		q.pending[device] = queued
		q.inflight[item.task.OperationID] = item
		item.streamed = stream
		claimed := now.UTC()
		item.claimedAt = &claimed
		view := q.operations[item.task.OperationID]
		previous := view
		view.Status, view.ClaimedAt = "running", &claimed
		q.operations[item.task.OperationID] = view
		if err := q.saveLocked(); err != nil {
			delete(q.inflight, item.task.OperationID)
			q.operations[item.task.OperationID] = previous
			item.claimedAt = nil
			q.pending[device] = append([]*localPending{item}, queued...)
			return nil, ""
		}
		task := item.task
		return &task, ""
	}
	return nil, ""
}

func localTaskDigest(task localagent.Task) string {
	return localagent.TaskDigest(task)
}

func localOperationFiles(receipt localagent.Receipt) []localOperationFile {
	files := make([]localOperationFile, 0, len(receipt.Artifacts))
	for _, item := range receipt.Artifacts {
		if !validLocalArtifact(item) {
			continue
		}
		files = append(files, localOperationFile{
			Name: item.Name, MediaType: item.MediaType, Bytes: item.Bytes, SHA256: item.SHA256,
			DownloadURL: "/api/local-agent/artifacts/" + receipt.OperationID + "/" + item.SHA256,
		})
	}
	return files
}

func boundedLocalOutput(value string) string {
	const limit = 32 << 10
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "\n[输出已截断；完整结果应作为文件产物返回]"
}

func validLocalArtifact(item localagent.Artifact) bool {
	if item.Name == "" || len(item.Name) > 512 || strings.ContainsAny(item.Name, "\r\n\x00") || item.Bytes < 0 || item.Bytes > localArtifactLimit || len(item.SHA256) != 64 || len(item.MediaType) > 128 || strings.ContainsAny(item.MediaType, "\r\n\x00") {
		return false
	}
	_, err := hex.DecodeString(item.SHA256)
	return err == nil && strings.ToLower(item.SHA256) == item.SHA256
}

// operationSnapshot keeps the pieces a receipt or cancellation changes for one
// operation. If the durable write fails they go back exactly as they were, so nobody
// is told about a state that only exists in memory.
type operationSnapshot struct {
	id                   string
	view                 localOperationView
	hadView              bool
	receipt              localagent.Receipt
	hadReceipt           bool
	order                []string
	hadCanceled          bool
	inflight             *localPending
	hadInflight          bool
	inflightCanceled     bool
	inflightCancelReason string
}

func (q *localQueue) snapshotOperation(id string) operationSnapshot {
	view, hadView := q.operations[id]
	receipt, hadReceipt := q.receipts[id]
	inflight, hadInflight := q.inflight[id]
	_, hadCanceled := q.canceled[id]
	s := operationSnapshot{id: id, view: view, hadView: hadView, receipt: receipt, hadReceipt: hadReceipt,
		order: append([]string(nil), q.order...), hadCanceled: hadCanceled, inflight: inflight, hadInflight: hadInflight}
	if inflight != nil {
		s.inflightCanceled, s.inflightCancelReason = inflight.canceled, inflight.cancelReason
	}
	return s
}

func (q *localQueue) restoreOperation(s operationSnapshot) {
	if s.hadView {
		q.operations[s.id] = s.view
	} else {
		delete(q.operations, s.id)
	}
	if s.hadReceipt {
		q.receipts[s.id] = s.receipt
	} else {
		delete(q.receipts, s.id)
	}
	if s.hadCanceled {
		q.canceled[s.id] = true
	} else {
		delete(q.canceled, s.id)
	}
	if s.hadInflight {
		q.inflight[s.id] = s.inflight
	} else {
		delete(q.inflight, s.id)
	}
	if s.inflight != nil {
		s.inflight.canceled, s.inflight.cancelReason = s.inflightCanceled, s.inflightCancelReason
	}
	q.order = s.order
}

// complete settles a receipt. The bool values are "was inflight" and "reconciled an
// interrupted operation"; only the second means recovery should look at the turn,
// because a repeated receipt must not re-read the disk.
func (q *localQueue) complete(device string, receipt localagent.Receipt) (*localPending, bool, bool, error) {
	if len(receipt.Artifacts) > 16 {
		return nil, false, false, errors.New("receipt contains too many artifacts")
	}
	for _, artifact := range receipt.Artifacts {
		if !validLocalArtifact(artifact) {
			return nil, false, false, errors.New("receipt contains invalid artifact metadata")
		}
	}
	for _, sha := range receipt.PendingArtifacts {
		known := false
		for _, artifact := range receipt.Artifacts {
			if artifact.SHA256 == sha {
				known = true
				break
			}
		}
		if !known {
			return nil, false, false, errors.New("receipt names an unknown pending artifact")
		}
	}
	q.mu.Lock()
	item, ok := q.inflight[receipt.OperationID]
	if !ok {
		if prior, found := q.receipts[receipt.OperationID]; found && q.operations[receipt.OperationID].DeviceID == device && reflect.DeepEqual(prior, receipt) {
			err := q.saveLocked()
			q.mu.Unlock()
			return nil, false, false, err
		}
		view, found := q.operations[receipt.OperationID]
		storedTask, taskStored := q.tasks[receipt.OperationID]
		if found && view.DeviceID == device && view.ClaimedAt != nil && view.Status == "interrupted" && receipt.Protocol == localagent.Protocol && receipt.RequestSHA256 == view.RequestSHA && (!taskStored || localTaskDigest(storedTask) == view.RequestSHA) {
			switch receipt.Status {
			case "completed", "failed", "rejected", "canceled":
				snap := q.snapshotOperation(receipt.OperationID)
				q.receipts[receipt.OperationID] = receipt
				q.order = append(q.order, receipt.OperationID)
				view.Files = localOperationFiles(receipt)
				view.ArtifactsPending = len(receipt.PendingArtifacts)
				view.Status, view.Output, view.Error, view.Artifacts = receipt.Status, boundedLocalOutput(receipt.Output), receipt.Error, len(view.Files)
				completed := receipt.CompletedAt
				if completed.IsZero() {
					completed = time.Now().UTC()
				}
				view.CompletedAt = &completed
				// The interrupted row may be days old; a late receipt must extend its
				// retention the same way a normal completion does.
				view.RetainUntil = completed.Add(localOperationRetention)
				q.operations[receipt.OperationID] = view
				err := q.saveLocked()
				if err != nil {
					q.restoreOperation(snap)
					q.mu.Unlock()
					return nil, false, false, err
				}
				q.trimReceiptsLocked()
				q.mu.Unlock()
				return nil, false, true, nil
			}
		}
		if found && view.DeviceID == device && view.Status == "canceled" && receipt.Protocol == localagent.Protocol && receipt.RequestSHA256 == view.RequestSHA {
			// The work was canceled while the endpoint was away. It is already
			// terminal: accept the late report without rewriting what happened, so
			// the endpoint can close cleanly instead of retrying against a 409.
			q.mu.Unlock()
			return nil, false, false, nil
		}
		q.mu.Unlock()
		return nil, false, false, errors.New("operation is not running")
	}
	if item.device != device {
		q.mu.Unlock()
		return nil, false, false, errors.New("operation belongs to another device")
	}
	if receipt.Protocol != localagent.Protocol || receipt.OperationID != item.task.OperationID || receipt.RequestSHA256 != localTaskDigest(item.task) {
		q.mu.Unlock()
		return nil, false, false, errors.New("receipt does not match the claimed task")
	}
	switch receipt.Status {
	case "completed", "failed", "rejected", "canceled":
	default:
		q.mu.Unlock()
		return nil, false, false, errors.New("receipt status is invalid")
	}
	snap := q.snapshotOperation(receipt.OperationID)
	delete(q.inflight, receipt.OperationID)
	delete(q.canceled, receipt.OperationID)
	view := q.operations[receipt.OperationID]
	if view.Status != "canceled" {
		q.receipts[receipt.OperationID] = receipt
		view.Files = localOperationFiles(receipt)
		view.ArtifactsPending = len(receipt.PendingArtifacts)
		view.Status, view.Output, view.Error, view.Artifacts = receipt.Status, boundedLocalOutput(receipt.Output), receipt.Error, len(view.Files)
		completed := receipt.CompletedAt
		if completed.IsZero() {
			completed = time.Now().UTC()
		}
		view.CompletedAt = &completed
		view.RetainUntil = completed.Add(localOperationRetention)
		q.operations[receipt.OperationID] = view
	}
	q.order = append(q.order, receipt.OperationID)
	saveErr := q.saveLocked()
	if saveErr != nil {
		// Nothing is confirmed until the receipt is on disk. Keep the task inflight and
		// its waiter unanswered so the same receipt can be submitted again.
		q.restoreOperation(snap)
		q.mu.Unlock()
		return nil, false, false, saveErr
	}
	q.trimReceiptsLocked()
	q.wakeStreamLocked(device)
	q.mu.Unlock()
	if ok && item.waiting != nil {
		// A waiting channel can already hold an expiry or cancel notice. The caller
		// has that answer; the receipt is recorded either way, so never block the
		// HTTP handler on a full buffer.
		select {
		case item.waiting <- receipt:
		default:
		}
	}
	return item, true, false, saveErr
}

// cancel removes a queued task immediately, but a running task only enters
// cancel_requested. The endpoint owns the terminal fact: it may report canceled,
// completed or failed after observing the request, and the host records that
// receipt instead of pretending a request rolled work back.
func (q *localQueue) cancel(operationID string, reason string) bool {
	q.mu.Lock()
	snap := q.snapshotOperation(operationID)
	var found *localPending
	var pendingDevice string
	var previousPending []*localPending
	queuedCancellation := false
	for device, queued := range q.pending {
		for index, item := range queued {
			if item.task.OperationID == operationID {
				pendingDevice, previousPending = device, queued
				q.pending[device] = append(append([]*localPending(nil), queued[:index]...), queued[index+1:]...)
				// An operation must not sit in both maps; clearing the inflight entry
				// here is belt and braces for that state, and a no-op on the normal path.
				delete(q.inflight, operationID)
				found = item
				queuedCancellation = true
				break
			}
		}
	}
	if item := q.inflight[operationID]; item != nil {
		found = item
		item.canceled, item.cancelReason = true, reason
	}
	if found != nil {
		view := q.operations[operationID]
		// A second cancel must never walk a settled operation backwards.
		switch view.Status {
		case "canceled", "completed", "failed", "rejected", "outcome_unknown":
			q.mu.Unlock()
			return true
		}
		q.canceled[operationID] = true
		view.Error = reason
		if queuedCancellation {
			now := time.Now().UTC()
			view.Status, view.CompletedAt = "canceled", &now
			view.RetainUntil = now.Add(localOperationRetention)
		} else {
			view.Status, view.CompletedAt = "cancel_requested", nil
		}
		q.operations[operationID] = view
		if err := q.saveLocked(); err != nil {
			// The cancellation is not confirmed until it is durable. Put the task and
			// any running flag back; the caller can retry.
			q.restoreOperation(snap)
			if pendingDevice != "" {
				q.pending[pendingDevice] = previousPending
			}
			q.mu.Unlock()
			return false
		}
		q.wakeStreamLocked(found.device)
	}
	q.mu.Unlock()
	if found != nil && queuedCancellation {
		select {
		case found.waiting <- localagent.Receipt{Protocol: localagent.Protocol, OperationID: operationID, Status: "canceled", Error: reason, CompletedAt: time.Now().UTC()}:
		default:
		}
	}
	return found != nil
}

func (q *localQueue) cancelRequested(operationID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.canceled[operationID]
}

func (q *localQueue) deviceOwns(operationID, device string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	view, ok := q.operations[operationID]
	return ok && view.DeviceID == device
}

func (q *localQueue) snapshot(configured map[string]string) ([]localDeviceState, []localOperationView) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	q.pruneExpiredLocked(now)
	devices := make([]localDeviceState, 0, len(configured))
	for id := range configured {
		state := q.devices[id]
		state.DeviceID, state.Configured = id, true
		state.Online = !state.LastSeen.IsZero() && now.Sub(state.LastSeen) < 45*time.Second
		devices = append(devices, state)
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].DeviceID < devices[j].DeviceID })
	operations := make([]localOperationView, 0, len(q.operations))
	for _, item := range q.operations {
		operations = append(operations, item)
	}
	sort.Slice(operations, func(i, j int) bool { return operations[i].CreatedAt.After(operations[j].CreatedAt) })
	if len(operations) > 50 {
		operations = operations[:50]
	}
	return devices, operations
}

func (q *localQueue) artifactUploadAllowed(operationID, device string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.inflight[operationID]
	if item != nil {
		return item.device == device && !q.canceled[operationID]
	}
	view := q.operations[operationID]
	if view.DeviceID != device {
		return false
	}
	// A finished operation may still be owed attachments: the endpoint reports
	// the command finished first and delivers the files when they are readable.
	if receipt, ok := q.receipts[operationID]; ok && len(receipt.Artifacts) > 0 {
		return true
	}
	return view.Status == "interrupted" && view.ClaimedAt != nil
}

// artifactUploaded recounts the artifacts still missing after one landed, so a
// late delivery clears the pending mark without another receipt.
func (q *localQueue) artifactUploaded(operationID, dir string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	receipt, ok := q.receipts[operationID]
	if !ok {
		return
	}
	missing := 0
	for _, artifact := range receipt.Artifacts {
		if _, err := os.Stat(filepath.Join(dir, artifact.SHA256)); err != nil {
			missing++
		}
	}
	view, found := q.operations[operationID]
	if !found || view.ArtifactsPending == missing {
		return
	}
	view.ArtifactsPending = missing
	q.operations[operationID] = view
	_ = q.saveLocked()
}

func (q *localQueue) artifact(operationID, digest string) (localagent.Artifact, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if view, ok := q.operations[operationID]; !ok || view.RetainUntil.IsZero() || time.Now().After(view.RetainUntil) {
		return localagent.Artifact{}, false
	}
	if receipt, ok := q.receipts[operationID]; ok {
		for _, item := range receipt.Artifacts {
			if item.SHA256 == digest && validLocalArtifact(item) {
				return item, true
			}
		}
	}
	if view, found := q.operations[operationID]; found {
		for _, file := range view.Files {
			item := localagent.Artifact{Name: file.Name, MediaType: file.MediaType, Bytes: file.Bytes, SHA256: file.SHA256}
			if item.SHA256 == digest && validLocalArtifact(item) {
				return item, true
			}
		}
	}
	return localagent.Artifact{}, false
}

func (q *localQueue) scopedOperation(operationID, sessionID, roleID string) (localOperationView, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pruneExpiredLocked(time.Now())
	view, ok := q.operations[operationID]
	task, taskOK := q.tasks[operationID]
	if !ok || !taskOK || task.SessionID != sessionID || task.RoleID != roleID {
		return localOperationView{}, false
	}
	return view, true
}

type localTaskScope struct {
	SessionID string
	RoleID    string
	RequestID string
}

func (scope localTaskScope) bind(task localagent.Task) localagent.Task {
	task.SessionID, task.RoleID, task.RequestID = scope.SessionID, scope.RoleID, scope.RequestID
	return task
}

// localAgentTools exposes the configured execution endpoint to the model.
func (s *Server) localAgentTools(scope localTaskScope) []probe.Tool {
	devices := s.config.LocalAgent.Devices
	if len(devices) == 0 {
		return nil
	}
	names := make([]string, 0, len(devices))
	for id := range devices {
		names = append(names, id)
	}
	sort.Strings(names)
	read := probe.Tool{
		Name:    "local_workspace",
		Kind:    "read",
		Order:   780,
		Timeout: s.localAgentWait() + 5*time.Second,
		Usage: "when the user mentions a file, folder or program on their own computer — 我的电脑, 本机, 桌面, 本地, \"on my machine\" — try this before answering that you have no access, because a paired machine may be online. " +
			"A refusal here is a fact (the endpoint was off); guessing that no channel exists is not. If the call times out, say the endpoint is not running.",
		Description: "Read, list or search files in a paired workspace. Paths are workspace-relative. Use batch_inspect for several read-only inspections when the endpoint advertises it.",
		Parameters: json.RawMessage(`{"type":"object","properties":{` +
			`"kind":{"type":"string","enum":["list","read","search","batch_inspect"],"description":"what to do"},` +
			`"path":{"type":"string","description":"workspace-relative path for list or read"},` +
			`"query":{"type":"string","description":"substring for search"},"inspection":` + execplane.InspectionSchema +
			`},"required":["kind"],"additionalProperties":false}`),
		Present: func(raw json.RawMessage) (string, string) {
			var v struct{ Path, Query string }
			_ = json.Unmarshal(raw, &v)
			if v.Path != "" {
				return "读取本机", v.Path
			}
			return "搜索本机", v.Query
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (probe.ToolResult, error) {
			return s.runLocalTask(ctx, raw, scope)
		},
	}
	write := probe.Tool{Name: "local_workspace_write", Kind: "edit", Order: 781, Timeout: s.localAgentWait() + 5*time.Second,
		Description: "Create or replace one bounded UTF-8 file in the paired computer workspace. The expected hash makes the write fail if the file changed; use missing only for a new file.",
		Usage:       "read the file first, then request the smallest exact edit. This always requires explicit user approval.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string","maxLength":262144},"expected_sha256":{"type":"string","description":"current lowercase SHA-256 or missing"}},"required":["path","content","expected_sha256"],"additionalProperties":false}`),
		Decision:    probe.DecisionRequired, Risk: probe.RiskHigh, ApprovalRequired: true,
		Present: func(raw json.RawMessage) (string, string) {
			var v struct{ Path string }
			_ = json.Unmarshal(raw, &v)
			return "写入本机", v.Path
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (probe.ToolResult, error) {
			return s.runLocalWrite(ctx, raw, scope)
		},
	}
	action := probe.Tool{Name: "local_action", Kind: "execute", Order: 782, Timeout: s.localAgentWait() + 5*time.Second,
		Description: "Run one fixed action configured by the owner on the paired computer. This never accepts a shell command or arguments.",
		Usage:       "use only for an action the user explicitly requested. This always requires explicit user approval.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"action":{"type":"string"}},"required":["action"],"additionalProperties":false}`),
		Decision:    probe.DecisionRequired, Risk: probe.RiskHigh, ApprovalRequired: true,
		Present: func(raw json.RawMessage) (string, string) {
			var v struct{ Action string }
			_ = json.Unmarshal(raw, &v)
			return "本机动作", v.Action
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (probe.ToolResult, error) {
			return s.runLocalAction(ctx, raw, scope)
		},
	}
	share := probe.Tool{Name: "local_file_share", Kind: "read", Order: 783, Timeout: s.localAgentWait() + 5*time.Second,
		Description: "Upload one existing file from the paired workspace to the server and offer it to the user as an authenticated download.", Usage: "use only when the user asks to receive that exact local file. This always requires explicit approval because file contents leave the computer.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`), Decision: probe.DecisionRequired, Risk: probe.RiskHigh, ApprovalRequired: true,
		Present: func(raw json.RawMessage) (string, string) {
			var v struct {
				Path string `json:"path"`
			}
			_ = json.Unmarshal(raw, &v)
			return "发送本机文件", v.Path
		}, Execute: func(ctx context.Context, raw json.RawMessage) (probe.ToolResult, error) {
			return s.runLocalShare(ctx, raw, scope)
		}}
	jobStart := probe.Tool{Name: "local_job_start", Kind: "execute", Order: 784, Timeout: 5 * time.Second,
		Description: "Start one fixed owner-configured action on the paired computer without waiting for it to finish. Returns an operation_id; use local_job_status before claiming success or retrying.",
		Usage:       "use for an explicitly requested action that may take longer than one model step. Starting always requires approval. Never start the same job again merely because its result is still queued or running.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"action":{"type":"string"}},"required":["action"],"additionalProperties":false}`),
		Decision:    probe.DecisionRequired, Risk: probe.RiskHigh, ApprovalRequired: true,
		Present: func(raw json.RawMessage) (string, string) {
			var v struct {
				Action string `json:"action"`
			}
			_ = json.Unmarshal(raw, &v)
			return "启动本机任务", v.Action
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (probe.ToolResult, error) {
			return s.runLocalJobStart(ctx, raw, scope)
		}}
	jobStatus := probe.Tool{Name: "local_job_status", Kind: "read", Order: 785, Timeout: 25 * time.Second,
		PollIDField: "operation_id",
		Description: "Query a previously started local job by operation_id. Only jobs from the current conversation and role are visible.",
		Usage:       "query before retrying an uncertain or long-running local job; queued and running are not success.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"operation_id":{"type":"string"}},"required":["operation_id"],"additionalProperties":false}`),
		Present: func(raw json.RawMessage) (string, string) {
			var v struct {
				OperationID string `json:"operation_id"`
			}
			_ = json.Unmarshal(raw, &v)
			return "查看本机任务", v.OperationID
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (probe.ToolResult, error) {
			value, err := probe.AwaitReceipt(ctx, func(context.Context) (string, error) {
				result, err := s.runLocalJobStatus(raw, scope)
				return result.Output, err
			})
			return probe.ToolResult{Output: value}, err
		}}
	endpointStatus := probe.Tool{Name: "local_endpoint_status", Kind: "read", Order: 786, Timeout: 3 * time.Second,
		Description: "List paired execution endpoints, whether each is online, its declared capabilities and owner-configured fixed action names. This does not run anything.",
		Usage:       "use before proposing a local action when the available endpoint or fixed action name is unknown.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		Present: func(json.RawMessage) (string, string) {
			return "查看本机执行端", "能力与在线状态"
		},
		Execute: func(_ context.Context, _ json.RawMessage) (probe.ToolResult, error) {
			devices, _ := s.localQueue.snapshot(s.config.LocalAgent.Devices)
			return encoded(map[string]any{"devices": devices, "default_device": s.config.LocalAgent.DefaultDevice, "os_sandbox": false, "free_shell": false})
		}}
	return []probe.Tool{read, write, action, share, jobStart, jobStatus, endpointStatus}
}

func (s *Server) localAgentWait() time.Duration {
	if s.config.LocalAgent.Wait > 0 {
		return s.config.LocalAgent.Wait
	}
	return 60 * time.Second
}

func (s *Server) runLocalTask(ctx context.Context, raw json.RawMessage, scope localTaskScope) (probe.ToolResult, error) {
	var input struct {
		Kind       string                 `json:"kind"`
		Path       string                 `json:"path"`
		Query      string                 `json:"query"`
		Inspection []execplane.Inspection `json:"inspection"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return probe.ToolResult{}, errors.New("invalid request")
	}
	if input.Kind == "batch_inspect" {
		if err := execplane.ValidateInspection(input.Inspection); err != nil {
			return probe.ToolResult{}, err
		}
		device, err := s.localAgentDevice()
		if err != nil {
			return probe.ToolResult{}, err
		}
		s.localQueue.mu.Lock()
		supported := slices.Contains(s.localQueue.devices[device].Capabilities, "batch_inspect")
		s.localQueue.mu.Unlock()
		if !supported {
			return probe.ToolResult{}, errors.New("endpoint does not advertise batch_inspect; use individual read-only calls")
		}
	}
	return s.dispatchLocalTask(ctx, scope.bind(localagent.Task{Kind: input.Kind, Path: input.Path, Query: input.Query, Inspection: input.Inspection}))
}

func (s *Server) runLocalWrite(ctx context.Context, raw json.RawMessage, scope localTaskScope) (probe.ToolResult, error) {
	var input struct {
		Path           string `json:"path"`
		Content        string `json:"content"`
		ExpectedSHA256 string `json:"expected_sha256"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return probe.ToolResult{}, errors.New("invalid request")
	}
	return s.dispatchLocalTask(ctx, scope.bind(localagent.Task{Kind: "write", Path: input.Path, Content: input.Content, ExpectedSHA256: input.ExpectedSHA256}))
}

func (s *Server) runLocalAction(ctx context.Context, raw json.RawMessage, scope localTaskScope) (probe.ToolResult, error) {
	var input struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return probe.ToolResult{}, errors.New("invalid request")
	}
	return s.dispatchLocalTask(ctx, scope.bind(localagent.Task{Kind: "exec", Action: input.Action}))
}

func (s *Server) runLocalShare(ctx context.Context, raw json.RawMessage, scope localTaskScope) (probe.ToolResult, error) {
	var input struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return probe.ToolResult{}, errors.New("invalid request")
	}
	return s.dispatchLocalTask(ctx, scope.bind(localagent.Task{Kind: "share", Artifacts: []string{input.Path}}))
}

func (s *Server) runLocalJobStart(_ context.Context, raw json.RawMessage, scope localTaskScope) (probe.ToolResult, error) {
	var input struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &input) != nil || strings.TrimSpace(input.Action) == "" {
		return probe.ToolResult{}, errors.New("invalid local job request")
	}
	device, err := s.localAgentDevice()
	if err != nil {
		return probe.ToolResult{}, err
	}
	operationID, err := newOperationID()
	if err != nil {
		return probe.ToolResult{}, err
	}
	task := scope.bind(localagent.Task{Protocol: localagent.Protocol, OperationID: operationID, Kind: "exec", Action: input.Action})
	if _, err := s.localQueue.enqueue(task, device, 10*time.Minute); err != nil {
		return probe.ToolResult{}, errors.New("local job could not be recorded; nothing was queued")
	}
	return encoded(map[string]any{"operation_id": operationID, "status": "queued", "device_id": device, "instruction": "use local_job_status to observe the terminal result; do not resubmit while queued or running"})
}

func (s *Server) runLocalJobStatus(raw json.RawMessage, scope localTaskScope) (probe.ToolResult, error) {
	var input struct {
		OperationID string `json:"operation_id"`
	}
	if json.Unmarshal(raw, &input) != nil || !strings.HasPrefix(input.OperationID, "op_") {
		return probe.ToolResult{}, errors.New("invalid local operation id")
	}
	view, ok := s.localQueue.scopedOperation(input.OperationID, scope.SessionID, scope.RoleID)
	if !ok {
		return probe.ToolResult{}, errors.New("local operation is unavailable in this conversation")
	}
	return encoded(view)
}

// localAgentDevice names the endpoint a command runs on. It never picks between
// several endpoints: an operator wrote the device list down, so an ambiguous
// target is a configuration error rather than something to break a tie over. The
// old fallback took the first key of a map, whose order is random, so the same
// request ran on different machines from one call to the next.
func (s *Server) localAgentDevice() (string, error) {
	if device := strings.TrimSpace(s.config.LocalAgent.DefaultDevice); device != "" {
		if _, ok := s.config.LocalAgent.Devices[device]; !ok {
			return "", errors.New("the configured default computer is unavailable; check the endpoint configuration")
		}
		return device, nil
	}
	ids := make([]string, 0, len(s.config.LocalAgent.Devices))
	for id := range s.config.LocalAgent.Devices {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	switch len(ids) {
	case 0:
		return "", errors.New("no computer execution endpoint is configured")
	case 1:
		return ids[0], nil
	}
	return "", fmt.Errorf("several computer endpoints are configured (%s); set a default device before running commands", strings.Join(ids, ", "))
}

func (s *Server) dispatchLocalTask(ctx context.Context, task localagent.Task) (probe.ToolResult, error) {
	device, err := s.localAgentDevice()
	if err != nil {
		return probe.ToolResult{}, err
	}
	operationID, err := newOperationID()
	if err != nil {
		return probe.ToolResult{}, err
	}
	task.Protocol, task.OperationID = localagent.Protocol, operationID
	raw, err := json.Marshal(task)
	if err != nil {
		return probe.ToolResult{}, err
	}
	profile := "read-only"
	if task.Kind == "exec" || task.Kind == "write" {
		profile = "workspace-write"
	}
	req := execplane.ExecRequest{OperationID: operationID, RequestSHA256: localTaskDigest(task),
		SessionID: task.SessionID, RoleID: task.RoleID, ToolName: task.Kind, ArgsJSON: raw,
		Profile: profile, TimeoutSec: int(s.localAgentWait() / time.Second)}
	target, err := (execplane.ToolRouter{LocalDevice: execplane.LocalTarget{
		DeviceID: device,
		Dispatch: func(ctx context.Context, request execplane.ExecRequest, emit func(execplane.ExecEvent)) error {
			return s.executeLocalRequest(ctx, device, request, emit)
		},
	}}).Resolve(execplane.TargetLocalDevice)
	if err != nil {
		return probe.ToolResult{}, err
	}
	var receipt localagent.Receipt
	err = target.ExecuteStream(ctx, req, func(event execplane.ExecEvent) {
		switch event.Type {
		case "done":
			_ = json.Unmarshal(event.ResultJSON, &receipt)
		case "stdout_delta":
			probe.EmitToolOutput(ctx, operationID, "stdout", event.Chunk)
		case "stderr_delta":
			probe.EmitToolOutput(ctx, operationID, "stderr", event.Chunk)
		}
	})
	if err != nil {
		return probe.ToolResult{}, err
	}
	if receipt.OperationID != operationID {
		return probe.ToolResult{}, errors.New("missing local execution receipt")
	}
	return localReceiptResult(receipt)
}

func (s *Server) executeLocalRequest(ctx context.Context, device string, request execplane.ExecRequest, emit func(execplane.ExecEvent)) error {
	var task localagent.Task
	if json.Unmarshal(request.ArgsJSON, &task) != nil || task.OperationID != request.OperationID ||
		task.SessionID != request.SessionID || task.RoleID != request.RoleID || task.Kind != request.ToolName ||
		localTaskDigest(task) != request.RequestSHA256 {
		return errors.New("local execution request scope or digest mismatch")
	}
	operationID := task.OperationID
	probe.MarkRemoteExecution(ctx, operationID)
	if err := ctx.Err(); err != nil {
		return err
	}
	item, err := s.localQueue.enqueue(task, device, s.localAgentWait()+10*time.Second)
	if err != nil {
		return errors.New("local task could not be recorded; the device was not asked to run it")
	}
	defer s.localQueue.cancel(operationID, "caller stopped waiting")
	timer := time.NewTimer(s.localAgentWait())
	defer timer.Stop()
	for {
		select {
		case delta := <-item.output:
			emit(execplane.ExecEvent{Type: delta.Stream + "_delta", Chunk: delta.Chunk})
		case receipt := <-item.waiting:
			for len(item.output) != 0 {
				delta := <-item.output
				emit(execplane.ExecEvent{Type: delta.Stream + "_delta", Chunk: delta.Chunk})
			}
			raw, err := json.Marshal(receipt)
			if err == nil {
				emit(execplane.ExecEvent{Type: "done", ResultJSON: raw})
			}
			return err
		case <-ctx.Done():
			return errors.New("the local endpoint stopped responding; query the original operation before retrying")
		case <-timer.C:
			return fmt.Errorf("no receipt from endpoint %q within %s; query operation %s before retrying", device, s.localAgentWait(), operationID)
		}
	}
}

// localReceiptResult turns an endpoint receipt into a tool result.
func localReceiptResult(receipt localagent.Receipt) (probe.ToolResult, error) {
	artifacts := make([]map[string]any, 0, len(receipt.Artifacts))
	for _, item := range receipt.Artifacts {
		artifacts = append(artifacts, map[string]any{"name": item.Name, "media_type": item.MediaType, "bytes": item.Bytes, "sha256": item.SHA256, "download_url": "/api/local-agent/artifacts/" + receipt.OperationID + "/" + item.SHA256})
	}
	result, err := encoded(map[string]any{
		"status":    receipt.Status,
		"output":    receipt.Output,
		"entries":   receipt.Entries,
		"artifacts": artifacts,
		"error":     receipt.Error,
		"guard":     receipt.Guard,
	})
	if err != nil {
		return probe.ToolResult{}, err
	}
	if receipt.Status != "completed" {
		result.Output = fmt.Sprintf("本机执行未成功（%s）：%s", receipt.Status, receipt.Error)
	}
	return result, nil
}

func newOperationID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "op_" + hex.EncodeToString(b[:]), nil
}

// localAgentAuthorized resolves a bearer token to a configured device id.
func (s *Server) localAgentAuthorized(r *http.Request) (string, bool) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	device := strings.TrimSpace(r.Header.Get("X-Chat-Agent-ID"))
	expected, ok := s.config.LocalAgent.Devices[device]
	if !ok {
		return "", false
	}
	if subtle.ConstantTimeCompare([]byte(expected), []byte(token)) != 1 {
		return "", false
	}
	return device, true
}

func (s *Server) localAgentClaim(w http.ResponseWriter, r *http.Request) {
	device, ok := s.localAgentAuthorized(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unknown device or bad token"})
		return
	}
	var input struct {
		Protocol     string   `json:"protocol"`
		DeviceID     string   `json:"device_id"`
		Capabilities []string `json:"capabilities"`
		Actions      []string `json:"actions"`
	}
	if !decodeInput(w, r, &input) {
		return
	}
	if input.DeviceID != "" && input.DeviceID != device {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "device id mismatch"})
		return
	}
	if input.Protocol != localagent.Protocol {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "unsupported local agent protocol"})
		return
	}
	input.Capabilities = validLocalDeclarations(input.Capabilities, 32)
	input.Actions = validLocalDeclarations(input.Actions, 32)
	task := s.localQueue.claim(device, input.Capabilities, input.Actions)
	if task == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) localAgentCancelState(w http.ResponseWriter, r *http.Request) {
	device, ok := s.localAgentAuthorized(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unknown device or bad token"})
		return
	}
	if !s.localQueue.deviceOwns(r.PathValue("operation"), device) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "operation belongs to another device"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancel_requested": s.localQueue.cancelRequested(r.PathValue("operation"))})
}

func (s *Server) localAgentStatus(w http.ResponseWriter, r *http.Request) {
	devices, operations := s.localQueue.snapshot(s.config.LocalAgent.Devices)
	writeJSON(w, http.StatusOK, map[string]any{"configured": len(s.config.LocalAgent.Devices) > 0, "default_device": s.config.LocalAgent.DefaultDevice, "devices": devices, "operations": operations})
}

func (s *Server) cancelLocalOperation(w http.ResponseWriter, r *http.Request) {
	if !s.localQueue.cancel(r.PathValue("operation"), "用户从本机工作台取消") {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "任务已结束或不存在"})
		return
	}
	_, operations := s.localQueue.snapshot(s.config.LocalAgent.Devices)
	for _, item := range operations {
		if item.OperationID == r.PathValue("operation") {
			writeJSON(w, http.StatusAccepted, item)
			return
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

func validLocalDeclarations(values []string, limit int) []string {
	seen := map[string]bool{}
	out := make([]string, 0, min(len(values), limit))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || len(value) > 64 || strings.ContainsAny(value, "\r\n\x00") || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
		if len(out) == limit {
			break
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) localAgentComplete(w http.ResponseWriter, r *http.Request) {
	device, ok := s.localAgentAuthorized(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unknown device or bad token"})
		return
	}
	operationID := r.PathValue("operation")
	var input struct {
		DeviceID string             `json:"device_id"`
		Receipt  localagent.Receipt `json:"receipt"`
	}
	if !decodeInput(w, r, &input) {
		return
	}
	if input.DeviceID != "" && input.DeviceID != device {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "device id mismatch"})
		return
	}
	receipt := input.Receipt
	if receipt.OperationID == "" {
		receipt.OperationID = operationID
	}
	if receipt.OperationID != operationID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "receipt operation id does not match the path"})
		return
	}
	item, _, reconciled, err := s.localQueue.complete(device, receipt)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	if item == nil && reconciled {
		s.resumeReconciledRemote(receipt.OperationID)
	}
	w.WriteHeader(http.StatusNoContent)
}
