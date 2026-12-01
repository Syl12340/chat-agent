//go:build linux

package workspace

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"chat-agent/internal/webtools"
)

// Each operation owns a different proxy socket. The command can talk to the
// proxy but cannot reach any other host socket or route.
func startPackageProxy(ctx context.Context, path string, hosts []string) (func(), error) {
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	slots := make(chan struct{}, 8)
	server := &http.Server{ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 2 * time.Second, MaxHeaderBytes: 8192}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port, err := net.SplitHostPort(r.Host)
		host = strings.ToLower(host)
		if r.Method != http.MethodConnect || err != nil || port != "443" ||
			r.RequestURI != r.Host || !slices.Contains(hosts, host) {
			http.Error(w, "package proxy permits HTTPS CONNECT to configured hosts only", http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "package proxy busy", http.StatusTooManyRequests)
			return
		}
		servePackageTunnel(lifetime, w, host)
	})
	go func() { _ = server.Serve(listener) }()
	return func() {
		cancel()
		_ = server.Close()
	}, nil
}

type helloReader struct {
	net.Conn
	reader io.Reader
}

func (r helloReader) Read(p []byte) (int, error)  { return r.reader.Read(p) }
func (r helloReader) Write(p []byte) (int, error) { return len(p), nil }

// Inspect only the first TLS ClientHello, then forward it verbatim. This
// keeps end-to-end TLS and rejects opaque non-TLS CONNECT payloads.
func servePackageTunnel(ctx context.Context, w http.ResponseWriter, host string) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "package proxy unavailable", http.StatusServiceUnavailable)
		return
	}
	client, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || rw.Flush() != nil {
		return
	}
	prefix := new(bytes.Buffer)
	observed := ""
	abort := errors.New("ClientHello inspected")
	tlsConn := tls.Server(helloReader{client, io.TeeReader(io.LimitReader(rw.Reader, 64<<10), prefix)}, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(info *tls.ClientHelloInfo) (*tls.Config, error) {
			observed = strings.ToLower(info.ServerName)
			return nil, abort
		},
	})
	if err := tlsConn.HandshakeContext(ctx); !errors.Is(err, abort) || observed != host {
		return
	}
	dialContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	upstream, err := webtools.DialPublicHTTPS(dialContext, host)
	cancel()
	if err != nil {
		return
	}
	defer upstream.Close()
	stopUpstream := context.AfterFunc(ctx, func() { _ = upstream.Close() })
	defer stopUpstream()
	deadline := time.Now().Add(2 * time.Minute)
	_ = client.SetDeadline(deadline)
	_ = upstream.SetDeadline(deadline)
	if _, err := prefix.WriteTo(upstream); err != nil {
		return
	}
	tunnel(ctx, client, rw.Reader, upstream, 128<<20)
}

func tunnel(ctx context.Context, client net.Conn, reader io.Reader, upstream net.Conn, budget int64) {
	closeBoth := func() {
		_ = client.Close()
		_ = upstream.Close()
	}
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	copyHalf := func(dst net.Conn, source io.Reader) {
		_, err := io.CopyN(dst, source, budget)
		if errors.Is(err, io.EOF) {
			if half, ok := dst.(interface{ CloseWrite() error }); ok && half.CloseWrite() == nil {
				return
			}
		}
		// An I/O failure or an exhausted budget terminates both directions.
		closeBoth()
	}
	done := make(chan struct{})
	go func() {
		copyHalf(upstream, reader)
		close(done)
	}()
	copyHalf(client, upstream)
	<-done
}

func startNamespaceBridge(ctx context.Context, socket string) (string, func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	stopListener := context.AfterFunc(lifetime, func() { _ = listener.Close() })
	done := make(chan struct{})
	slots := make(chan struct{}, 8)
	go func() {
		defer close(done)
		defer stopListener()
		var tunnels sync.WaitGroup
		defer tunnels.Wait()
		defer cancel()
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				tunnels.Go(func() {
					defer func() { <-slots }()
					defer client.Close()
					upstream, err := (&net.Dialer{Timeout: time.Second}).DialContext(lifetime, "unix", socket)
					if err != nil {
						return
					}
					defer upstream.Close()
					deadline := time.Now().Add(3 * time.Minute)
					_ = client.SetDeadline(deadline)
					_ = upstream.SetDeadline(deadline)
					tunnel(lifetime, client, client, upstream, 128<<20)
				})
			default:
				_ = client.Close()
			}
		}
	}()
	return "http://" + listener.Addr().String(), func() { cancel(); <-done }, nil
}
