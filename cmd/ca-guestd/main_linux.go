package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Podman's init forwards signals and reaps children. This command keeps the
// guest alive between jobs and becomes bash when launched by podman exec.
func main() {
	switch {
	case len(os.Args) == 2 && os.Args[1] == "idle":
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
		<-stop
	case len(os.Args) == 2 && os.Args[1] == "shell":
		const maxScript = 32 << 10
		script, err := io.ReadAll(io.LimitReader(os.Stdin, maxScript+1))
		if err != nil || len(script) > maxScript {
			fmt.Fprintln(os.Stderr, "could not read a bounded shell script")
			os.Exit(2)
		}
		err = syscall.Exec("/bin/bash", []string{"bash", "--noprofile", "--norc", "-c", string(script)}, os.Environ())
		fmt.Fprintln(os.Stderr, err)
		os.Exit(126)
	case len(os.Args) == 3 && os.Args[1] == "reap":
		reapToken(os.Args[2])
	default:
		fmt.Fprintln(os.Stderr, "usage: ca-guestd idle | shell | reap <token>")
		os.Exit(2)
	}
}

func reapToken(token string) {
	if strings.TrimSpace(token) == "" {
		os.Exit(2)
	}
	needle := []byte("CA_EXEC_TOKEN=" + token + "\x00")
	entries, err := os.ReadDir("/proc")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	self := os.Getpid()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 2 || pid == self {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ"))
		if err != nil {
			continue
		}
		if bytes.Contains(env, needle) || bytes.HasPrefix(env, needle[:len(needle)-1]) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}
