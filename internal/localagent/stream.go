package localagent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const StreamProtocol = "ca.local-agent.stream.v1"
const StreamPath = "/api/local-agent/v1/stream"

var ErrStreamUnsupported = errors.New("server does not offer local-agent streams")

type streamJob struct {
	id      string
	digest  string
	cancel  context.CancelFunc
	output  chan StreamFrame
	done    chan struct{}
	receipt Receipt
}

type StreamFrame struct {
	Type          string   `json:"type"`
	Protocol      string   `json:"protocol,omitempty"`
	DeviceID      string   `json:"device_id,omitempty"`
	Capabilities  []string `json:"capabilities,omitempty"`
	Actions       []string `json:"actions,omitempty"`
	Pending       []string `json:"pending_receipts,omitempty"`
	Task          *Task    `json:"task,omitempty"`
	Receipt       *Receipt `json:"receipt,omitempty"`
	OperationID   string   `json:"operation_id,omitempty"`
	RequestSHA256 string   `json:"request_sha256,omitempty"`
	Stream        string   `json:"stream,omitempty"`
	Chunk         string   `json:"chunk,omitempty"`
	Reason        string   `json:"reason,omitempty"`
}

func (c *Carrier) capabilities() []string {
	return append(append([]string(nil), Kinds...), "artifact-metadata", "cancel-poll")
}

func (c *Carrier) RunStream(ctx context.Context, executor *Executor) error {
	header := make(http.Header)
	header.Set("Authorization", "Bearer "+c.Token)
	header.Set("X-Chat-Agent-ID", c.Device)
	// A redirect must not carry the device token or downgrade the connection.
	client := *c.Client
	client.Timeout = 10 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	conn, response, err := websocket.Dial(ctx, c.BaseURL+StreamPath, &websocket.DialOptions{
		HTTPClient: &client, HTTPHeader: header, CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if response != nil && (response.StatusCode == http.StatusNotFound ||
			response.StatusCode == http.StatusMethodNotAllowed || response.StatusCode == http.StatusNotImplemented ||
			response.StatusCode == http.StatusUpgradeRequired) {
			return ErrStreamUnsupported
		}
		return fmt.Errorf("local agent stream: %w", err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	scope := c.BaseURL + "\x00" + c.Device
	write := func(frame StreamFrame) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return wsjson.Write(ctx, conn, frame)
	}
	pending := executor.Store.pendingFor(scope)
	ids := make([]string, 0, len(pending))
	for _, receipt := range pending {
		if len(ids) == 64 {
			break
		}
		ids = append(ids, receipt.OperationID+":"+receipt.RequestSHA256)
	}
	if err := write(StreamFrame{Type: "hello", Protocol: StreamProtocol, DeviceID: c.Device,
		Pending: ids, Capabilities: c.capabilities(), Actions: c.Actions}); err != nil {
		return err
	}
	var hello StreamFrame
	handshake, stop := context.WithTimeout(ctx, 5*time.Second)
	err = wsjson.Read(handshake, conn, &hello)
	stop()
	if err != nil || hello.Type != "hello_ack" || hello.Protocol != StreamProtocol {
		return errors.New("invalid local agent stream handshake")
	}
	known := map[string]bool{}
	for _, id := range hello.Pending {
		known[id] = true
	}
	for _, receipt := range pending {
		if known[receipt.OperationID+":"+receipt.RequestSHA256] {
			// The server may already have the receipt while an attachment is
			// still missing. Uploads are idempotent, so try them before clearing.
			missing := c.uploadReceiptArtifacts(ctx, executor, receipt)
			if err := executor.Store.acknowledge(scope, receipt.OperationID); err != nil {
				return err
			}
			if len(missing) > 0 {
				if err := executor.Store.rememberArtifacts(scope, receipt.OperationID); err != nil {
					return err
				}
			}
			c.clearStreamJob(receipt.OperationID)
			continue
		}
		if err := c.sendStreamResult(ctx, conn, executor, scope, receipt); err != nil {
			return err
		}
		c.clearStreamJob(receipt.OperationID)
	}
	// Only the missing attachments are retried here; the command is not run again.
	for _, receipt := range executor.Store.ArtifactsPendingFor(scope) {
		missing := c.uploadReceiptArtifacts(ctx, executor, receipt)
		if len(missing) == 0 {
			if err := executor.Store.clearArtifactRetry(scope, receipt.OperationID); err != nil {
				return err
			}
		}
	}
	for {
		ready := StreamFrame{Type: "ready"}
		var detached chan struct{}
		c.streamMu.Lock()
		original := c.active
		c.streamMu.Unlock()
		if original != nil {
			ready.OperationID, ready.RequestSHA256 = original.id, original.digest
			detached = make(chan struct{})
			go func(job *streamJob, attached <-chan struct{}) {
				select {
				case <-job.done:
					// A restarted Core may have no live dispatch to send.
					// Reconnect to deliver the now-durable receipt in hello.
					_ = conn.CloseNow()
				case <-attached:
				case <-ctx.Done():
				}
			}(original, detached)
		}
		if err := write(ready); err != nil {
			if detached != nil {
				close(detached)
			}
			return err
		}
		var frame StreamFrame
		err := wsjson.Read(ctx, conn, &frame)
		if detached != nil {
			close(detached)
		}
		if err != nil {
			return err
		}
		if frame.Type != "task_dispatch" || frame.Task == nil ||
			frame.OperationID != frame.Task.OperationID || frame.RequestSHA256 != TaskDigest(*frame.Task) {
			return errors.New("invalid local agent stream dispatch")
		}
		if err := c.runStreamTask(ctx, conn, executor, scope, frame, write); err != nil {
			return err
		}
	}
}

func (c *Carrier) runStreamTask(ctx context.Context, conn *websocket.Conn, executor *Executor, scope string, frame StreamFrame, write func(StreamFrame) error) error {
	job, err := c.startStreamJob(ctx, executor, scope, frame)
	if err != nil {
		return err
	}
	readCtx, stopRead := context.WithCancel(ctx)
	// Canceling a websocket Read closes its connection. Keep a single reader
	// until the task is complete, then reuse that reader to receive the ACK.
	defer stopRead()
	incoming := make(chan StreamFrame, 2)
	readError := make(chan error, 1)
	go func() {
		for {
			var control StreamFrame
			if err := wsjson.Read(readCtx, conn, &control); err != nil {
				readError <- err
				return
			}
			if control.Type == "task_cancel" && control.OperationID == frame.OperationID {
				job.cancel()
				continue
			}
			select {
			case incoming <- control:
				return
			case <-readCtx.Done():
				return
			}
		}
	}()
drain:
	for {
		select {
		case output := <-job.output:
			if err := write(output); err != nil {
				return err
			}
		case <-job.done:
			for len(job.output) != 0 {
				if err := write(<-job.output); err != nil {
					return err
				}
			}
			break drain
		case err := <-readError:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	receipt := job.receipt
	receipt.PendingArtifacts = c.uploadReceiptArtifacts(ctx, executor, receipt)
	if err := write(StreamFrame{Type: "task_result", Receipt: &receipt}); err != nil {
		return err
	}
	select {
	case ack := <-incoming:
		if err := confirmStreamReceipt(executor, scope, receipt, ack); err != nil {
			return err
		}
		c.clearStreamJob(receipt.OperationID)
		if len(receipt.PendingArtifacts) > 0 {
			if err := executor.Store.rememberArtifacts(scope, receipt.OperationID); err != nil {
				return err
			}
		}
		return nil
	case err := <-readError:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(8 * time.Second):
		return errors.New("local agent result acknowledgement timed out")
	}
}

func (c *Carrier) startStreamJob(ctx context.Context, executor *Executor, scope string, frame StreamFrame) (*streamJob, error) {
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	if job := c.active; job != nil {
		if job.id != frame.OperationID || job.digest != frame.RequestSHA256 {
			return nil, errors.New("dispatch conflicts with the active local operation")
		}
		if frame.Reason != "" {
			job.cancel()
		}
		return job, nil
	}
	taskCtx, cancel := context.WithCancel(ctx)
	if frame.Reason != "" {
		cancel()
	}
	job := &streamJob{id: frame.OperationID, digest: frame.RequestSHA256, cancel: cancel,
		output: make(chan StreamFrame, 64), done: make(chan struct{})}
	c.active = job
	go func() {
		defer close(job.done)
		defer cancel()
		job.receipt = executor.execute(taskCtx, *frame.Task, scope, func(stream, chunk string) {
			select {
			case job.output <- StreamFrame{Type: "output_delta", OperationID: job.id,
				RequestSHA256: job.digest, Stream: stream, Chunk: strings.ToValidUTF8(chunk, "�")}:
			default:
			}
		})
	}()
	return job, nil
}

func (c *Carrier) clearStreamJob(id string) {
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	if c.active != nil && c.active.id == id {
		c.active = nil
	}
}

func (c *Carrier) sendStreamResult(ctx context.Context, conn *websocket.Conn, executor *Executor, scope string, receipt Receipt) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	type ackResult struct {
		frame StreamFrame
		err   error
	}
	acked := make(chan ackResult, 1)
	go func() {
		var ack StreamFrame
		err := wsjson.Read(ctx, conn, &ack)
		acked <- ackResult{ack, err}
	}()
	receipt.PendingArtifacts = c.uploadReceiptArtifacts(ctx, executor, receipt)
	if err := wsjson.Write(ctx, conn, StreamFrame{Type: "task_result", Receipt: &receipt}); err != nil {
		return err
	}
	select {
	case received := <-acked:
		if received.err != nil {
			return received.err
		}
		if err := confirmStreamReceipt(executor, scope, receipt, received.frame); err != nil {
			return err
		}
		if len(receipt.PendingArtifacts) > 0 {
			return executor.Store.rememberArtifacts(scope, receipt.OperationID)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(8 * time.Second):
		return errors.New("replayed local receipt acknowledgement timed out")
	}
}

func confirmStreamReceipt(executor *Executor, scope string, receipt Receipt, ack StreamFrame) error {
	if ack.Type != "task_ack" || ack.OperationID != receipt.OperationID || ack.RequestSHA256 != receipt.RequestSHA256 {
		return errors.New("local agent receipt acknowledgement mismatch")
	}
	return executor.Store.acknowledge(scope, receipt.OperationID)
}

// uploadReceiptArtifacts delivers the attachments and returns the digests it
// could not deliver. A missing or changed file must not end the connection:
// the receipt still reports that the command finished, and only the attachment
// stays owed (retried from the durable artifact queue, never by re-running).
func (c *Carrier) uploadReceiptArtifacts(ctx context.Context, executor *Executor, receipt Receipt) []string {
	var pending []string
	for _, artifact := range receipt.Artifacts {
		file, err := executor.Guard.OpenArtifact(artifact.Path)
		if err != nil {
			pending = append(pending, artifact.SHA256)
			continue
		}
		err = c.UploadArtifact(ctx, receipt.OperationID, artifact, file)
		_ = file.Close()
		if err != nil {
			pending = append(pending, artifact.SHA256)
		}
	}
	return pending
}
