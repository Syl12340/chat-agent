package hypercall

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
)

// ListenUnix binds a socket in a private directory owned by the trusted
// launcher. The launcher gives just that directory to exactly one guest.
func (b *Broker) ListenUnix(ctx context.Context, dir string) (func(), error) {
	info, err := os.Lstat(dir)
	if err != nil || !filepath.IsAbs(dir) || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, errors.New("hypercall socket needs an absolute private launcher directory")
	}
	path := filepath.Join(dir, "hypercall.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	serveCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		defer cancel()
		stop := context.AfterFunc(serveCtx, func() { _ = listener.Close() })
		defer stop()
		slots := make(chan struct{}, 8)
		var active sync.WaitGroup
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				break
			}
			select {
			case slots <- struct{}{}:
				active.Go(func() {
					defer func() { <-slots }()
					_ = b.ServeConn(serveCtx, conn)
				})
			default:
				_ = conn.Close()
			}
		}
		cancel()
		active.Wait()
	}()
	return func() { cancel(); <-stopped }, nil
}
