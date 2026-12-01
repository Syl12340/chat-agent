package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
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
	default:
		fmt.Fprintln(os.Stderr, "usage: ca-guestd idle | shell")
		os.Exit(2)
	}
}
