package api

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"

	"chat-agent/internal/localagent"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func (q *localQueue) wakeStreamLocked(device string) {
	if wake := q.streams[device]; wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (q *localQueue) openStream(device string) chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.streams[device] != nil {
		return nil
	}
	q.pruneExpiredLocked(time.Now())
	wake := make(chan struct{}, 1)
	q.streams[device] = wake
	return wake
}

func (q *localQueue) closeStream(device string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.streams, device)
	for _, item := range q.inflight {
		if item.device == device {
			item.disconnectedAt = time.Now()
		}
	}
	state := q.devices[device]
	state.Online = false
	state.LastSeen = time.Time{}
	q.devices[device] = state
}

func (q *localQueue) touchStream(device string, capabilities, actions []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.devices[device] = localDeviceState{DeviceID: device, Configured: true, Online: true, LastSeen: time.Now().UTC(),
		Capabilities: capabilities, Actions: actions}
}

func (q *localQueue) knownReceipts(device string, ids []string) []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	var known []string
	for _, key := range ids {
		id, digest, ok := strings.Cut(key, ":")
		if receipt, exists := q.receipts[id]; ok && exists && receipt.RequestSHA256 == digest && q.operations[id].DeviceID == device {
			known = append(known, key)
		}
	}
	if len(known) != 0 && q.saveLocked() != nil {
		return nil
	}
	return known
}

func (q *localQueue) streamOutput(device string, frame localagent.StreamFrame) {
	if (frame.Stream != "stdout" && frame.Stream != "stderr") || len(frame.Chunk) == 0 || len(frame.Chunk) > 8192 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.inflight[frame.OperationID]
	if item == nil || item.device != device || !item.streamed ||
		q.operations[frame.OperationID].RequestSHA != frame.RequestSHA256 ||
		item.outputBytes+len(frame.Chunk) > 64<<10 {
		return
	}
	item.outputBytes += len(frame.Chunk)
	select {
	case item.output <- frame:
	default:
	}
}

func (q *localQueue) reattachStream(device, operation, digest string) (*localagent.Task, string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	item := q.inflight[operation]
	if item == nil || item.device != device || !item.streamed || q.operations[operation].RequestSHA != digest {
		return nil, ""
	}
	task := item.task
	return &task, item.cancelReason
}

func (s *Server) localAgentStream(w http.ResponseWriter, r *http.Request) {
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	if r.TLS == nil && !net.ParseIP(remote).IsLoopback() {
		writeJSON(w, http.StatusUpgradeRequired, map[string]string{"error": "local agent streams require TLS"})
		return
	}
	device, ok := s.localAgentAuthorized(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unknown device or bad token"})
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	handshake, stop := context.WithTimeout(ctx, 5*time.Second)
	var hello localagent.StreamFrame
	err = wsjson.Read(handshake, conn, &hello)
	stop()
	if err != nil || hello.Type != "hello" || hello.Protocol != localagent.StreamProtocol || hello.DeviceID != device || len(hello.Pending) > 64 {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid local agent handshake")
		return
	}
	wake := s.localQueue.openStream(device)
	if wake == nil {
		_ = conn.Close(websocket.StatusPolicyViolation, "device already connected")
		return
	}
	defer s.localQueue.closeStream(device)
	caps, actions := validLocalDeclarations(hello.Capabilities, 32), validLocalDeclarations(hello.Actions, 32)
	s.localQueue.touchStream(device, caps, actions)
	write := func(frame localagent.StreamFrame) error {
		sendCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		return wsjson.Write(sendCtx, conn, frame)
	}
	known := s.localQueue.knownReceipts(device, hello.Pending)
	if err := write(localagent.StreamFrame{Type: "hello_ack", Protocol: localagent.StreamProtocol, Pending: known}); err != nil {
		return
	}
	for _, key := range known {
		operation, _, _ := strings.Cut(key, ":")
		s.resumeReconciledRemote(operation)
	}
	received := make(chan localagent.StreamFrame, 16)
	go func() {
		defer close(received)
		for {
			var frame localagent.StreamFrame
			if wsjson.Read(ctx, conn, &frame) != nil {
				return
			}
			select {
			case received <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	active, ready, cancelSent := "", false, false
	var readyOperation, readyDigest string
	for {
		if ready && active == "" {
			var task *localagent.Task
			var reason string
			if readyOperation != "" {
				task, reason = s.localQueue.reattachStream(device, readyOperation, readyDigest)
			} else {
				task, reason = s.localQueue.claimTask(device, caps, actions, true)
			}
			if task != nil {
				active, ready, cancelSent = task.OperationID, false, reason != ""
				if err := write(localagent.StreamFrame{Type: "task_dispatch", Task: task, OperationID: active,
					RequestSHA256: localagent.TaskDigest(*task), Reason: reason}); err != nil {
					return
				}
			}
		}
		if active != "" && !cancelSent && s.localQueue.cancelRequested(active) {
			if write(localagent.StreamFrame{Type: "task_cancel", OperationID: active, Reason: "operation canceled"}) != nil {
				return
			}
			cancelSent = true
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-heartbeat.C:
			ping, stop := context.WithTimeout(ctx, 4*time.Second)
			err := conn.Ping(ping)
			stop()
			if err != nil {
				return
			}
			s.localQueue.touchStream(device, caps, actions)
		case frame, ok := <-received:
			if !ok {
				return
			}
			switch frame.Type {
			case "ready":
				if active != "" {
					return
				}
				ready = true
				readyOperation, readyDigest = frame.OperationID, frame.RequestSHA256
			case "output_delta":
				s.localQueue.streamOutput(device, frame)
			case "task_result":
				if frame.Receipt == nil ||
					(active != "" && frame.Receipt.OperationID != active) {
					return
				}
				receipt := *frame.Receipt
				item, _, reconciled, err := s.localQueue.complete(device, receipt)
				if err != nil {
					// An invalid result is not acknowledged. Unknown completed
					// operations are left in the endpoint's bounded outbox.
					return
				}
				if write(localagent.StreamFrame{Type: "task_ack", OperationID: receipt.OperationID, RequestSHA256: receipt.RequestSHA256}) != nil {
					return
				}
				if item == nil && reconciled {
					s.resumeReconciledRemote(receipt.OperationID)
				}
				active = ""
			default:
				return
			}
		}
	}
}
