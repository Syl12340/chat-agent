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
	tunnel(client, rw.Reader, upstream, 128<<20)
}

func tunnel(client net.Conn, reader io.Reader, upstream net.Conn, budget int64) {
	done := make(chan struct{})
	go func() {
		_, _ = io.CopyN(upstream, reader, budget)
		_ = upstream.Close()
		close(done)
	}()
	_, _ = io.CopyN(client, upstream, budget)
	_ = client.Close()
	<-done
}

func startNamespaceBridge() (func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:18571")
	if err != nil {
		return nil, err
	}
	slots := make(chan struct{}, 8)
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					defer client.Close()
					upstream, err := net.DialTimeout("unix", "/run/ca-packages.sock", time.Second)
					if err != nil {
						return
					}
					defer upstream.Close()
					deadline := time.Now().Add(3 * time.Minute)
					_ = client.SetDeadline(deadline)
					_ = upstream.SetDeadline(deadline)
					tunnel(client, client, upstream, 128<<20)
				}()
			default:
				_ = client.Close()
			}
		}
	}()
	return func() { _ = listener.Close() }, nil
}
