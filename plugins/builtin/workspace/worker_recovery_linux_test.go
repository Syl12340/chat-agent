package workspace

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkerSocketReclaimsOnlyStaleSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "ca-worker-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "control.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	defer listener.Close()
	if _, err := claimWorkerSocket(path); err == nil {
		t.Fatal("live socket was reclaimed")
	}
	_ = listener.Close()
	release, err := claimWorkerSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("stale socket survived: %v", err)
	}
}

func TestNamespaceBridgePreservesHalfCloseAndCancelsActiveTunnel(t *testing.T) {
	dir, err := os.MkdirTemp("", "ca-bridge-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "packages.sock")
	upstream, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	_ = upstream.SetDeadline(time.Now().Add(5 * time.Second))
	address, stop, err := startNamespaceBridge(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	dial := func() *net.TCPConn {
		t.Helper()
		conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp4", strings.TrimPrefix(address, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		tcp := conn.(*net.TCPConn)
		_ = tcp.SetDeadline(time.Now().Add(2 * time.Second))
		t.Cleanup(func() { _ = tcp.Close() })
		return tcp
	}
	client := dial()
	conn, err := upstream.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	defer conn.Close()
	_, _ = io.WriteString(client, "fixture")
	_ = client.CloseWrite()
	if data, err := io.ReadAll(conn); err != nil || string(data) != "fixture" {
		t.Fatalf("upstream did not receive request and EOF: %q, %v", data, err)
	}
	_, _ = io.WriteString(conn, "response after EOF")
	_ = conn.Close()
	if data, err := io.ReadAll(client); err != nil || string(data) != "response after EOF" {
		t.Fatalf("response was truncated: %q, %v", data, err)
	}
	active := dial()
	next, err := upstream.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	stop()
	n, err := active.Read(make([]byte, 1))
	var timeout net.Error
	if n != 0 || err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatalf("active tunnel survived bridge shutdown: %d, %v", n, err)
	}
}
