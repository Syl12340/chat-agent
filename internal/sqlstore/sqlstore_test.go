package sqlstore

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openTestDB(t *testing.T) (*DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nested", "state.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, path
}

func TestOpenEnablesWALAndAppliesMigrationsOnce(t *testing.T) {
	db, path := openTestDB(t)
	ctx := context.Background()
	var mode string
	if err := db.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	version, err := db.SchemaVersion(ctx)
	if err != nil || version != 2 {
		t.Fatalf("schema version = %d, %v; want 2", version, err)
	}
	if err = db.Migrate(ctx); err != nil {
		t.Fatalf("second migrate failed: %v", err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if version, err = reopened.SchemaVersion(ctx); err != nil || version != 2 {
		t.Fatalf("reopened schema version = %d, %v", version, err)
	}
}

func TestRecordReceiptIsFirstWriteWins(t *testing.T) {
	db, _ := openTestDB(t)
	ctx := context.Background()
	first, created, err := db.RecordReceipt(ctx, "req-1", "turn", "digest-a")
	if err != nil || !created || first.Key != "req-1" || first.Payload != "digest-a" || first.CreatedAt.IsZero() {
		t.Fatalf("first receipt = %+v created=%v err=%v", first, created, err)
	}
	replay, created, err := db.RecordReceipt(ctx, "req-1", "turn", "digest-b")
	if err != nil || created {
		t.Fatalf("replay must not create: created=%v err=%v", created, err)
	}
	if replay.Payload != "digest-a" || !replay.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("replay returned a rewritten receipt: %+v", replay)
	}
	if _, _, err = db.RecordReceipt(ctx, "req-1", "care", "digest-a"); !errors.Is(err, ErrReceiptKindDrift) {
		t.Fatalf("kind drift was accepted: %v", err)
	}
	if _, _, err = db.RecordReceipt(ctx, "", "turn", "x"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("empty key accepted: %v", err)
	}
}

func TestPruneReceiptsKeepsRecentRows(t *testing.T) {
	db, _ := openTestDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	db.now = func() time.Time { return now.Add(-48 * time.Hour) }
	if _, _, err := db.RecordReceipt(ctx, "old", "turn", "a"); err != nil {
		t.Fatal(err)
	}
	db.now = func() time.Time { return now }
	if _, _, err := db.RecordReceipt(ctx, "fresh", "turn", "b"); err != nil {
		t.Fatal(err)
	}
	removed, err := db.PruneReceipts(ctx, now.Add(-24*time.Hour))
	if err != nil || removed != 1 {
		t.Fatalf("pruned = %d, %v; want 1", removed, err)
	}
	if _, created, err := db.RecordReceipt(ctx, "fresh", "turn", "b"); err != nil || created {
		t.Fatalf("fresh receipt was pruned: created=%v err=%v", created, err)
	}
}

func TestKVSurvivesReopen(t *testing.T) {
	db, path := openTestDB(t)
	ctx := context.Background()
	if err := db.Put(ctx, "note", "a", []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "note", "a", []byte("hello2")); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(ctx, "other", "a", []byte("x")); err != nil {
		t.Fatal(err)
	}
	value, ok, err := db.Get(ctx, "note", "a")
	if err != nil || !ok || string(value) != "hello2" {
		t.Fatalf("get = %q %v %v", value, ok, err)
	}
	if _, ok, err = db.Get(ctx, "note", "missing"); err != nil || ok {
		t.Fatalf("missing key = %v %v", ok, err)
	}
	list, err := db.List(ctx, "note")
	if err != nil || len(list) != 1 || string(list["a"]) != "hello2" {
		t.Fatalf("list = %v %v", list, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	value, ok, err = reopened.Get(ctx, "note", "a")
	if err != nil || !ok || string(value) != "hello2" {
		t.Fatalf("after reopen = %q %v %v", value, ok, err)
	}
	if removed, err := reopened.Delete(ctx, "note", "a"); err != nil || !removed {
		t.Fatalf("delete = %v %v", removed, err)
	}
	if err = reopened.Put(ctx, "", "x", nil); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("empty kind accepted: %v", err)
	}
}

func TestSQLStoreDeleteReceiptAndNoteRoundTrip(t *testing.T) {
	db, _ := openTestDB(t)
	ctx := context.Background()
	first, created, err := db.RecordReceipt(ctx, "note-key", "review-grade", "payload", "复习笔记")
	if err != nil || !created || first.Note != "复习笔记" {
		t.Fatalf("first receipt = %+v created=%v err=%v", first, created, err)
	}
	stored, ok, err := db.GetReceipt(ctx, "review-grade", "note-key")
	if err != nil || !ok || stored.Payload != "payload" || stored.Note != "复习笔记" {
		t.Fatalf("GetReceipt = %+v ok=%v err=%v", stored, ok, err)
	}
	if _, ok, err := db.GetReceipt(ctx, "other-kind", "note-key"); err != nil || ok {
		t.Fatalf("wrong kind returned a receipt: ok=%v err=%v", ok, err)
	}
	// A replay keeps the original note instead of overwriting it.
	replay, created, err := db.RecordReceipt(ctx, "note-key", "review-grade", "payload", "另一个注记")
	if err != nil || created || replay.Note != "复习笔记" {
		t.Fatalf("replay = %+v created=%v err=%v", replay, created, err)
	}
	if err = db.DeleteReceipt(ctx, "other-kind", "note-key"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := db.GetReceipt(ctx, "review-grade", "note-key"); !ok {
		t.Fatal("delete with the wrong kind removed the receipt")
	}
	if err = db.DeleteReceipt(ctx, "review-grade", "note-key"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := db.GetReceipt(ctx, "review-grade", "note-key"); err != nil || ok {
		t.Fatalf("deleted receipt still visible: ok=%v err=%v", ok, err)
	}
	again, created, err := db.RecordReceipt(ctx, "note-key", "review-grade", "payload2", "新注记")
	if err != nil || !created || again.Payload != "payload2" || again.Note != "新注记" {
		t.Fatalf("after delete = %+v created=%v err=%v", again, created, err)
	}
}
