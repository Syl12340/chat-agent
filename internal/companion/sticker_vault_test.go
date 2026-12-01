package companion

import (
	"os"
	"path/filepath"
	"testing"
)

// writeVault lays out a vault with one real image file and the given index body.
func writeVault(t *testing.T, index string, files ...string) *StickerVault {
	t.Helper()
	dir := t.TempDir()
	for _, name := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("PNG"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if index != "" {
		if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(index), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	vault, err := OpenStickerVault(dir)
	if err != nil {
		t.Fatalf("open vault: %v", err)
	}
	return vault
}

func TestStickerVaultFindsByTag(t *testing.T) {
	vault := writeVault(t, `{"version":1,"stickers":[
		{"id":"happy","file":"happy.png","tags":["开心","happy"]},
		{"id":"sleepy","file":"sleepy.png","tags":["困"]}
	]}`, "happy.png", "sleepy.png")
	if vault.Len() != 2 {
		t.Fatalf("len = %d", vault.Len())
	}
	sticker, ok := vault.Find("开心")
	if !ok || sticker.ID != "happy" {
		t.Fatalf("find 开心 = %+v, %v", sticker, ok)
	}
	// Tags are case and space insensitive so a model writing "Happy" still works.
	if sticker, ok := vault.Find("  HAPPY "); !ok || sticker.ID != "happy" {
		t.Fatalf("find HAPPY = %+v, %v", sticker, ok)
	}
	if _, ok := vault.Find("生气"); ok {
		t.Fatal("unknown tag should find nothing")
	}
	if path := vault.Path(sticker); filepath.Base(path) != "happy.png" {
		t.Fatalf("path = %q", path)
	}
}

func TestStickerVaultMissingDirectoryIsEmpty(t *testing.T) {
	vault, err := OpenStickerVault(filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatalf("a vault without stickers must still open: %v", err)
	}
	if vault.Len() != 0 {
		t.Fatalf("len = %d", vault.Len())
	}
	if _, ok := vault.Find("开心"); ok {
		t.Fatal("empty vault should find nothing")
	}
}

func TestStickerVaultRejectsPathTraversal(t *testing.T) {
	dir := t.TempDir()
	index := `{"version":1,"stickers":[{"id":"bad","file":"../../etc/passwd","tags":["x"]}]}`
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStickerVault(dir); err == nil {
		t.Fatal("a climbing path must be rejected")
	}
}

func TestStickerVaultRejectsMissingFile(t *testing.T) {
	dir := t.TempDir()
	index := `{"version":1,"stickers":[{"id":"gone","file":"gone.png","tags":["x"]}]}`
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStickerVault(dir); err == nil {
		t.Fatal("an index entry without a file must be rejected")
	}
}

func TestStickerVaultRejectsUnsupportedFormat(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sticker.svg"), []byte("<svg/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	index := `{"version":1,"stickers":[{"id":"vec","file":"sticker.svg","tags":["x"]}]}`
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStickerVault(dir); err == nil {
		t.Fatal("a format messaging clients cannot display must be rejected")
	}
}

func TestStickerVaultRejectsDuplicateID(t *testing.T) {
	vault := func() (*StickerVault, error) {
		return writeVaultErr(t, `{"version":1,"stickers":[
			{"id":"dup","file":"a.png","tags":["x"]},
			{"id":"dup","file":"b.png","tags":["y"]}
		]}`, "a.png", "b.png")
	}
	if _, err := vault(); err == nil {
		t.Fatal("duplicate ids must be rejected")
	}
}

func writeVaultErr(t *testing.T, index string, files ...string) (*StickerVault, error) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("PNG"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "index.json"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	return OpenStickerVault(dir)
}

func TestStickerVaultPickChoosesAmongCandidates(t *testing.T) {
	vault := writeVault(t, `{"version":1,"stickers":[
		{"id":"happy1","file":"a.png","tags":["开心"]},
		{"id":"happy2","file":"b.png","tags":["开心"]}
	]}`, "a.png", "b.png")
	vault.pick = func(int) int { return 1 }
	if sticker, ok := vault.Find("开心"); !ok || sticker.ID != "happy2" {
		t.Fatalf("find = %+v, %v", sticker, ok)
	}
}

func TestNilStickerVaultIsSafe(t *testing.T) {
	var vault *StickerVault
	if _, ok := vault.Find("开心"); ok {
		t.Fatal("nil vault should find nothing")
	}
	if vault.Len() != 0 || vault.Path(Sticker{}) != "" || vault.Tags() != nil {
		t.Fatal("nil vault should answer empty values")
	}
}
