//go:build !linux

package localagent

import "os/exec"

func configureActionCancellation(*exec.Cmd) {}
