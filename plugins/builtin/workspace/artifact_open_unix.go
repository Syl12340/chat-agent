//go:build unix

package workspace

import (
	"os"
	"syscall"
)

func openArtifactSource(root *os.Root, path string) (*os.File, error) {
	return root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
