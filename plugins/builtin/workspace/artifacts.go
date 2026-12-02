package workspace

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"chat-agent/internal/storage"
)

const artifactBudget = 256 << 20

// SnapshotDownload binds the digest to the bytes the caller will serve, even
// when a command changes the source during or after the read.
func SnapshotDownload(rootPath, path, expected string) (*bytes.Reader, string, error) {
	if !allowedPath(path) || path == "." || expected != "" && !validSHA256(expected) {
		return nil, "", errors.New("invalid workspace download receipt")
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, "", errors.New("workspace unavailable")
	}
	defer root.Close()
	file, err := openArtifactSource(root, path)
	if err != nil {
		return nil, "", errors.New("workspace file unavailable")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > downloadLimit {
		return nil, "", errors.New("workspace file is not regular or exceeds 32 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, downloadLimit+1))
	if err != nil || len(data) > downloadLimit {
		return nil, "", errors.New("workspace file could not be read within 32 MiB")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if expected != "" && digest != expected {
		return nil, "", errors.New("workspace file changed after sharing")
	}
	return bytes.NewReader(data), digest, nil
}

func (p *Plugin) artifactRoot() string {
	return filepath.Join(filepath.Dir(p.jobs.dir), "runtime")
}

func (p *Plugin) artifactDir(session string) string {
	return filepath.Join(p.artifactRoot(), session, "workspace-artifacts")
}

func (p *Plugin) saveArtifact(session, digest string, data *bytes.Reader) error {
	dir := p.artifactDir(session)
	path := filepath.Join(dir, digest)
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	sessions, err := os.ReadDir(p.artifactRoot())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	remaining := int64(artifactBudget) - data.Size()
	count := 0
	for _, entry := range sessions {
		if !entry.IsDir() || !storage.ValidID(entry.Name()) {
			continue
		}
		files, err := os.ReadDir(p.artifactDir(entry.Name()))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, file := range files {
			info, err := file.Info()
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return err
			}
			count++
			remaining -= info.Size()
			if remaining < 0 || count >= 2048 {
				return errors.New("workspace artifact storage is full")
			}
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	raw, err := io.ReadAll(data)
	if err != nil {
		return err
	}
	return storage.ReplaceDurable(path, raw)
}

func (p *Plugin) OpenArtifact(session, digest string) (*os.File, error) {
	if !storage.ValidID(session) || !validSHA256(digest) {
		return nil, os.ErrInvalid
	}
	return os.Open(filepath.Join(p.artifactDir(session), digest))
}

func DownloadMediaType(path string) string { return downloadMediaType(path) }
