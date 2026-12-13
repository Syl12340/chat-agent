package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"chat-agent/internal/localagent"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestLocalStreamReconnectUsesRecordedWrite(t *testing.T) {
	const device, token = "device-fixture", "fixture-token"
	server := &Server{config: Config{LocalAgent: LocalAgentConfig{Devices: map[string]string{device: token}}}, localQueue: newLocalQueue()}
	httpServer := httptest.NewServer(http.HandlerFunc(server.localAgentStream))
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	root := t.TempDir()
	guard, err := localagent.OpenGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	state := filepath.Join(t.TempDir(), "receipts.json")
	store, err := localagent.OpenReceiptStore(state)
	if err != nil {
		t.Fatal(err)
	}
	executor := &localagent.Executor{Guard: guard, Store: store}
	task := localagent.Task{Protocol: localagent.Protocol, OperationID: "op_reconnect", Kind: "write", Path: "check.txt", Content: "first write", ExpectedSHA256: "missing"}
	item := mustEnqueue(t, server.localQueue, task, device, time.Minute)
	header := http.Header{"Authorization": {"Bearer " + token}, "X-Chat-Agent-ID": {device}}
	conn, _, err := websocket.Dial(ctx, httpServer.URL, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := wsjson.Write(ctx, conn, localagent.StreamFrame{Type: "hello", DeviceID: device, Protocol: localagent.StreamProtocol}); err != nil {
		t.Fatal(err)
	}
	var frame localagent.StreamFrame
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Type != "hello_ack" {
		t.Fatalf("handshake: %+v %v", frame, err)
	}
	if err := wsjson.Write(ctx, conn, localagent.StreamFrame{Type: "ready"}); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Task == nil || frame.RequestSHA256 != localagent.TaskDigest(task) {
		t.Fatalf("dispatch: %+v %v", frame, err)
	}
	if got := executor.Execute(ctx, *frame.Task); got.Status != "completed" {
		t.Fatalf("write: %+v", got)
	}
	// Break the connection before delivering the first receipt.
	_ = conn.CloseNow()
	for {
		server.localQueue.mu.Lock()
		closed := server.localQueue.streams[device] == nil
		server.localQueue.mu.Unlock()
		if closed {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("old connection did not close")
		case <-time.After(10 * time.Millisecond):
		}
	}
	executor.Store, err = localagent.OpenReceiptStore(state)
	if err != nil {
		t.Fatal(err)
	}
	carrier := &localagent.Carrier{BaseURL: httpServer.URL, Device: device, Token: token}
	if err := carrier.Validate(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- carrier.RunStream(ctx, executor) }()
	defer func() { cancel(); <-done }()
	select {
	case got := <-item.waiting:
		if got.Status != "completed" || got.RequestSHA256 != localagent.TaskDigest(task) {
			t.Fatalf("replay tried the create again: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("reconnected client did not reconcile original receipt")
	}
	if got, err := os.ReadFile(filepath.Join(root, "check.txt")); err != nil || string(got) != "first write" {
		t.Fatalf("workspace effect: %q %v", got, err)
	}
}

func TestLocalStreamOutputAndCancel(t *testing.T) {
	const device, token = "device-fixture", "fixture-token"
	server := &Server{config: Config{LocalAgent: LocalAgentConfig{Devices: map[string]string{device: token}}}, localQueue: newLocalQueue()}
	httpServer := httptest.NewServer(http.HandlerFunc(server.localAgentStream))
	defer httpServer.Close()
	ctx, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	guard, err := localagent.OpenGuard(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	store, err := localagent.OpenReceiptStore(filepath.Join(t.TempDir(), "receipts.json"))
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executor := &localagent.Executor{Guard: guard, Store: store, Actions: map[string][]string{
		"fixture": {binary, "-test.run=^TestLocalStreamActionFixture$"},
	}}
	carrier := &localagent.Carrier{BaseURL: httpServer.URL, Device: device, Token: token}
	if err := carrier.Validate(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- carrier.RunStream(ctx, executor) }()
	defer func() { stop(); <-done }()
	task := localagent.Task{Protocol: localagent.Protocol, OperationID: "op_live", Kind: "exec", Action: "fixture"}
	start := time.Now()
	item := mustEnqueue(t, server.localQueue, task, device, time.Minute)
	select {
	case got := <-item.output:
		if got.Stream != "stdout" || got.Chunk != "fixture-live\n" {
			t.Fatalf("unexpected tool output: %+v", got)
		}
		t.Logf("dispatch to first output: %s", time.Since(start))
	case <-ctx.Done():
		t.Fatal("no streaming output from running command")
	}
	cancelStart := time.Now()
	if !server.localQueue.cancel(task.OperationID, "fixture canceled") {
		t.Fatal("command should still be running")
	}
	select {
	case got := <-item.waiting:
		if got.Status != "canceled" {
			t.Fatalf("wrong final state: %+v", got)
		}
		t.Logf("cancel to receipt: %s", time.Since(cancelStart))
	case <-ctx.Done():
		t.Fatal("stream cancellation did not settle")
	}
}

func TestLocalStreamActionFixture(t *testing.T) {
	if os.Getenv("CHAT_LOCAL_AGENT") != "1" {
		return
	}
	fmt.Println("fixture-live")
	time.Sleep(30 * time.Second)
}
