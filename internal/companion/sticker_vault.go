package companion

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// A sticker vault is a character's own collection of reaction images, indexed by
// the feeling they express. It is deliberately a local directory plus a small JSON
// index: a character that pulls stickers from the internet at send time is a
// character that can be made to send anything an attacker hosts.

// Sticker is one entry in a vault.
type Sticker struct {
	ID   string   `json:"id"`
	File string   `json:"file"`
	Tags []string `json:"tags"`
}

// StickerVault answers "which image does this character use for 开心".
type StickerVault struct {
	mu      sync.Mutex
	dir     string
	entries []Sticker
	byTag   map[string][]int
	// pick returns an index in [0,n). Nil picks the first candidate, which keeps a
	// test reproducible and a single-sticker vault trivial.
	pick func(n int) int
}

// maximumStickerBytes bounds one file so a misconfigured vault cannot fill a chat
// with a huge image the provider then has to upload.
const maximumStickerBytes = 8 << 20

// stickerExtensions is the set of formats messaging clients display inline.
var stickerExtensions = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}

// OpenStickerVault reads the index in dir. A missing directory yields an empty
// vault rather than an error: a character without stickers still talks.
func OpenStickerVault(dir string) (*StickerVault, error) {
	vault := &StickerVault{dir: dir, byTag: map[string][]int{}}
	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if errors.Is(err, os.ErrNotExist) {
		return vault, nil
	}
	if err != nil {
		return nil, err
	}
	var index struct {
		Version  int       `json:"version"`
		Stickers []Sticker `json:"stickers"`
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return nil, errors.New("invalid sticker index")
	}
	if index.Version != 1 {
		return nil, errors.New("unsupported sticker index version")
	}
	seen := map[string]bool{}
	for _, entry := range index.Stickers {
		if err := vault.validate(entry); err != nil {
			return nil, err
		}
		if seen[entry.ID] {
			return nil, errors.New("duplicate sticker id")
		}
		seen[entry.ID] = true
		position := len(vault.entries)
		vault.entries = append(vault.entries, entry)
		for _, tag := range entry.Tags {
			key := normalizeStickerTag(tag)
			if key == "" {
				continue
			}
			vault.byTag[key] = append(vault.byTag[key], position)
		}
	}
	return vault, nil
}

// validate rejects an entry that could read outside the vault or that points at a
// file the character cannot actually send.
func (v *StickerVault) validate(entry Sticker) error {
	if strings.TrimSpace(entry.ID) == "" || len(entry.ID) > 64 {
		return errors.New("sticker needs an id")
	}
	file := strings.TrimSpace(entry.File)
	if file == "" || filepath.IsAbs(file) || strings.Contains(file, "..") {
		// A relative path that climbs out of the vault is how a sticker index turns
		// into a file-read primitive.
		return errors.New("sticker file must be relative to the vault")
	}
	if !stickerExtensions[strings.ToLower(filepath.Ext(file))] {
		return errors.New("unsupported sticker format")
	}
	info, err := os.Stat(filepath.Join(v.dir, filepath.FromSlash(file)))
	if err != nil {
		return errors.New("sticker file is missing")
	}
	if !info.Mode().IsRegular() || info.Size() > maximumStickerBytes {
		return errors.New("sticker file is not a usable image")
	}
	return nil
}

// Find returns the sticker for the first tag that has one, chosen among candidates.
func (v *StickerVault) Find(tags ...string) (Sticker, bool) {
	if v == nil {
		return Sticker{}, false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, tag := range tags {
		candidates := v.byTag[normalizeStickerTag(tag)]
		if len(candidates) == 0 {
			continue
		}
		position := candidates[0]
		if v.pick != nil && len(candidates) > 1 {
			position = candidates[v.pick(len(candidates))]
		}
		return v.entries[position], true
	}
	return Sticker{}, false
}

// Path is the absolute file to send. It is only ever inside the vault because every
// entry was validated on the way in.
func (v *StickerVault) Path(sticker Sticker) string {
	if v == nil {
		return ""
	}
	return filepath.Join(v.dir, filepath.FromSlash(sticker.File))
}

// Tags lists the tags the vault knows, for a settings screen or a diagnostic.
func (v *StickerVault) Tags() []string {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	tags := make([]string, 0, len(v.byTag))
	for tag := range v.byTag {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	return tags
}

// Len is how many stickers the vault holds.
func (v *StickerVault) Len() int {
	if v == nil {
		return 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return len(v.entries)
}

func normalizeStickerTag(tag string) string {
	return strings.ToLower(strings.TrimSpace(tag))
}
