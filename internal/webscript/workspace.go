package webscript

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

// A step may read an approved workspace file and publish an export into it, and
// nothing else: no absolute paths, no host directory listing, no writes outside the
// relative tree the workspace tool already owns. The path rule is passed in rather
// than reimplemented, so the script environment cannot drift from the path filter
// the workspace tools enforce.
//
// WorkspaceFS is not a general filesystem object for the plan. The plan has no
// operation that takes a host path, which is why the field named "workspace" in the
// object model is two ops (read, list) plus the export destination.
type WorkspaceFS struct {
	root *os.Root
	// valid is the caller's path filter; it is what keeps ".ssh" or "../etc" out.
	valid func(string) bool
	// mu is the plugin's write mutex. Exports and workspace_write must not interleave
	// between the check and the rename, or two writers can both believe they saw the
	// same previous content.
	mu *sync.Mutex
}

// NewWorkspaceFS binds the script environment to the approved workspace.
func NewWorkspaceFS(root *os.Root, valid func(string) bool, mu *sync.Mutex) *WorkspaceFS {
	if mu == nil {
		mu = &sync.Mutex{}
	}
	return &WorkspaceFS{root: root, valid: valid, mu: mu}
}

// TextLimit is how much of one workspace file a step may read into the model
// transcript. The workspace_read tool pages anything larger; a plan step that needs
// more should read it in a workspace tool call instead.
const textLimit = 12 << 10

func (w *WorkspaceFS) check(path string) error {
	if w == nil || w.root == nil {
		return failure(StageWorkspace, CodeWorkspacePath, "no approved workspace is attached to this call, so workspace files and exports are unavailable")
	}
	if path == "." || !w.valid(path) {
		return failure(StageWorkspace, CodeWorkspacePath, "the path must be a relative path inside the approved workspace, without dot-prefixed parts")
	}
	return nil
}

// Read returns the text of one workspace file, refusing anything that is not
// bounded UTF-8 so the model is never handed binary data as prose.
func (w *WorkspaceFS) Read(path string) (string, int, string, bool, error) {
	if err := w.check(path); err != nil {
		return "", 0, "", false, err
	}
	info, err := w.root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", 0, "", false, failure(StageWorkspace, CodeWorkspaceMissing, "that workspace file does not exist or is not a regular file")
	}
	file, err := w.root.Open(path)
	if err != nil {
		return "", 0, "", false, failure(StageWorkspace, CodeWorkspaceMissing, "that workspace file could not be opened")
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, textLimit+1))
	if err != nil {
		return "", 0, "", false, failure(StageWorkspace, CodeWorkspaceMissing, "that workspace file could not be read")
	}
	truncated := len(b) > textLimit
	if truncated {
		b = b[:textLimit]
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
	}
	if !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
		return "", 0, "", false, failure(StageWorkspace, CodeUnsupportedValue, "that workspace file is not bounded UTF-8 text")
	}
	sum := sha256.Sum256(b)
	return string(b), len(b), fmt.Sprintf("%x", sum[:]), truncated, nil
}

// List returns one directory of the approved workspace, bounded.
func (w *WorkspaceFS) List(path string) ([]string, error) {
	if w == nil || w.root == nil {
		return nil, failure(StageWorkspace, CodeWorkspacePath, "no approved workspace is attached to this call")
	}
	if path != "." && !w.valid(path) {
		return nil, failure(StageWorkspace, CodeWorkspacePath, "the path must be a relative path inside the approved workspace")
	}
	root, err := w.root.OpenRoot(path)
	if err != nil {
		return nil, failure(StageWorkspace, CodeWorkspaceMissing, "that workspace directory is unavailable")
	}
	defer root.Close()
	directory, err := root.Open(".")
	if err != nil {
		return nil, failure(StageWorkspace, CodeWorkspaceMissing, "that workspace directory is unavailable")
	}
	defer directory.Close()
	items, err := directory.ReadDir(100)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, failure(StageWorkspace, CodeWorkspaceMissing, "that workspace directory could not be listed")
	}
	names := make([]string, 0, len(items))
	for _, entry := range items {
		if !w.valid(entry.Name()) || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	return names, nil
}

// Export publishes bytes into the approved workspace.
//
// Overwriting is refused unless the caller proves it knows what is there
// (expected == the current digest) or the bytes are identical. That is the same
// rule workspace_write applies, and it is what stops a re-run of a plan from
// quietly replacing a document a person edited in between. The write goes through a
// private temporary file and a rename, so a half-written export never becomes a file
// the workspace tools serve.
func (w *WorkspaceFS) Export(path string, data []byte, expected string, maxBytes int) (string, error) {
	if err := w.check(path); err != nil {
		return "", err
	}
	if len(data) > maxBytes {
		return "", &Failure{Stage: StageWorkspace, Code: CodeExportTooLarge, Message: fmt.Sprintf("the export is larger than the %d byte limit; export fewer rows or split it", maxBytes)}
	}
	sum := sha256.Sum256(data)
	digest := fmt.Sprintf("%x", sum[:])
	w.mu.Lock()
	defer w.mu.Unlock()
	existing, statErr := w.root.Lstat(path)
	switch {
	case statErr == nil && existing.Mode().IsRegular():
		current, readErr := w.readAll(path, maxBytes)
		if readErr != nil {
			return "", readErr
		}
		currentDigest := fmt.Sprintf("%x", sha256.Sum256(current))
		if expected == "" {
			if currentDigest == digest {
				return digest, nil
			}
			return "", &Failure{Stage: StageWorkspace, Code: CodeExportExists, Message: "a different file already exists at that path; choose another name, or pass expected_sha256 from workspace.read to replace it deliberately"}
		}
		if expected != "missing" && currentDigest != expected {
			return "", &Failure{Stage: StageWorkspace, Code: CodeExportExists, Message: "the file at that path changed since it was read; read it again before replacing it"}
		}
		if expected == "missing" {
			return "", &Failure{Stage: StageWorkspace, Code: CodeExportExists, Message: "expected_sha256=missing means a new file, but that path already exists"}
		}
	case statErr == nil && !existing.Mode().IsRegular():
		return "", failure(StageWorkspace, CodeExportExists, "something that is not a regular file already exists at that export path")
	case statErr != nil && !errors.Is(statErr, os.ErrNotExist):
		return "", failure(StageWorkspace, CodeWorkspacePath, "that export path cannot be verified")
	case expected != "" && expected != "missing":
		return "", failure(StageWorkspace, CodeWorkspaceMissing, "expected_sha256 was given but no file exists at that path")
	}
	parent := filepath.ToSlash(filepath.Dir(path))
	if parent != "." {
		if err := w.root.MkdirAll(parent, 0o700); err != nil {
			return "", failure(StageWorkspace, CodeWorkspacePath, "the export directory could not be created")
		}
	}
	var random [8]byte
	if _, err := io.ReadFull(rand.Reader, random[:]); err != nil {
		return "", failure(StageWorkspace, CodeExportFailed, "could not allocate a scratch name")
	}
	temporary := filepath.ToSlash(filepath.Join(parent, ".ca-export-"+hex.EncodeToString(random[:])))
	file, err := w.root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", failure(StageWorkspace, CodeExportFailed, "the export could not be written")
	}
	defer func() { _ = w.root.Remove(temporary) }()
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", failure(StageWorkspace, CodeExportFailed, "the export could not be written")
	}
	if errors.Is(statErr, os.ErrNotExist) {
		if err := w.root.Link(temporary, path); err != nil {
			if errors.Is(err, os.ErrExist) {
				return "", failure(StageWorkspace, CodeExportExists, "a file appeared at that path before publication")
			}
			return "", failure(StageWorkspace, CodeExportFailed, "the export could not be published")
		}
	} else if err := w.root.Rename(temporary, path); err != nil {
		return "", failure(StageWorkspace, CodeExportFailed, "the export could not be published")
	}
	return digest, nil
}

func (w *WorkspaceFS) readAll(path string, maxBytes int) ([]byte, error) {
	file, err := w.root.Open(path)
	if err != nil {
		return nil, failure(StageWorkspace, CodeWorkspaceMissing, "the existing file could not be opened for verification")
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil || len(b) > maxBytes {
		return nil, failure(StageWorkspace, CodeWorkspaceMissing, "the existing file could not be verified")
	}
	return b, nil
}

// Status describes the workspace for web.info without exposing a host path.
func (w *WorkspaceFS) Status() map[string]any {
	if w == nil || w.root == nil {
		return map[string]any{"available": false}
	}
	return map[string]any{"available": true, "read_limit": textLimit}
}

// maxExportBytes bounds one published file. It matches what workspace_write
// accepts, so an export can be edited and re-shared by the same tools.
const maxExportBytes = 256 << 10

// exportFormat is the small set of formats this environment can publish. Anything
// else is refused by name so the caller can correct it, rather than being written
// as JSON with the wrong extension.
func exportFormat(name, format string) (string, error) {
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".json":
			return "json", nil
		case ".csv":
			return "csv", nil
		case ".md", ".markdown":
			return "md", nil
		case ".txt":
			return "txt", nil
		}
		return "", failure(StageScript, CodeInvalidStep, "a format is required when the name has no .json, .csv, .md or .txt extension")
	}
	switch format {
	case "json", "csv", "md", "txt":
		return format, nil
	default:
		return "", failure(StageScript, CodeInvalidStep, "format must be json, csv, md or txt")
	}
}

// withExtension gives an export the extension its format implies when the caller
// named no extension at all.
func withExtension(name, format string) string {
	if filepath.Ext(name) != "" {
		return name
	}
	switch format {
	case "csv":
		return name + ".csv"
	case "md":
		return name + ".md"
	case "txt":
		return name + ".txt"
	default:
		return name + ".json"
	}
}

// listNames filters a directory listing by a lower-case substring, which is how
// workspace.list narrows a long directory without a pattern language.
func listNames(names []string, filter string) []string {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return names
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if strings.Contains(strings.ToLower(name), filter) {
			out = append(out, name)
		}
	}
	return out
}
