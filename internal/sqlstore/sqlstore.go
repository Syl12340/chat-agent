// Package sqlstore is the zero-CGO SQLite storage engine: modernc.org/sqlite
// is pure Go, so CGO_ENABLED=0 cross builds keep working. It owns the small
// amount of state that wants transactions — a generic key/value table and an
// idempotency receipt ledger that makes request replays harmless.
package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrInvalidKey       = errors.New("sqlstore: invalid key")
	ErrReceiptKindDrift = errors.New("sqlstore: receipt key reused for a different kind")
)

// DB is one SQLite database file. Writes are serialised on a single connection;
// WAL still lets readers (and a crash-recovery reopen) proceed without waiting.
type DB struct {
	db   *sql.DB
	path string
	now  func() time.Time
}

type migration struct {
	version    int
	statements []string
}

// migrations are append-only: never edit one that has shipped.
var migrations = []migration{
	{version: 1, statements: []string{
		`CREATE TABLE IF NOT EXISTS kv (
			kind TEXT NOT NULL,
			key TEXT NOT NULL,
			value BLOB NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (kind, key)
		)`,
		`CREATE TABLE IF NOT EXISTS receipts (
			key TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			payload TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS receipts_created_at ON receipts(created_at)`,
	}},
	{version: 2, statements: []string{
		`ALTER TABLE receipts ADD COLUMN note TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS receipts_kind ON receipts(kind)`,
	}},
}

// pragmaDSN builds a modernc.org/sqlite DSN that carries every required PRAGMA.
// PRAGMAs are per-connection: running them once after Open would be lost when
// the pool reconnects or a second connection is ever allowed.
func pragmaDSN(path string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash}
	query := u.Query()
	for _, pragma := range []string{
		"busy_timeout(5000)",
		"journal_mode(WAL)",
		"synchronous(NORMAL)",
		"foreign_keys(ON)",
	} {
		query.Add("_pragma", pragma)
	}
	u.RawQuery = query.Encode()
	return u.String()
}

// Open creates the database (and its directory) if needed, configures WAL and
// applies any pending migrations.
func Open(path string) (*DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, ErrInvalidKey
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	sqlDB, err := sql.Open("sqlite", pragmaDSN(path))
	if err != nil {
		return nil, err
	}
	// One connection matches SQLite's single-writer model; the PRAGMAs live in
	// the DSN so they apply even if this limit is ever raised.
	sqlDB.SetMaxOpenConns(1)
	db := &DB{db: sqlDB, path: path, now: func() time.Time { return time.Now().UTC() }}
	if err = db.Migrate(context.Background()); err != nil {
		sqlDB.Close()
		return nil, err
	}
	return db, nil
}

// Close releases the database file.
func (d *DB) Close() error { return d.db.Close() }

// Path is the database file location.
func (d *DB) Path() string { return d.path }

// Migrate applies pending migrations exactly once, in version order, each in
// its own transaction. Calling it again is a no-op.
func (d *DB) Migrate(ctx context.Context) error {
	if _, err := d.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return err
	}
	applied := map[int]bool{}
	for rows.Next() {
		var version int
		if err = rows.Scan(&version); err != nil {
			rows.Close()
			return err
		}
		applied[version] = true
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, m := range migrations {
		if applied[m.version] {
			continue
		}
		tx, err := d.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, statement := range m.statements {
			if _, err = tx.ExecContext(ctx, statement); err != nil {
				tx.Rollback()
				return fmt.Errorf("sqlstore: migration %d: %w", m.version, err)
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`, m.version, d.now().UnixMilli()); err != nil {
			tx.Rollback()
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// SchemaVersion is the highest applied migration.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var version sql.NullInt64
	if err := d.db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		return 0, err
	}
	return int(version.Int64), nil
}

func validKey(key string) bool {
	return key != "" && len(key) <= 200 && !strings.ContainsRune(key, 0)
}

// Receipt is one remembered first occurrence of a request key.
type Receipt struct {
	Key       string    `json:"key"`
	Kind      string    `json:"kind"`
	Payload   string    `json:"payload"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// RecordReceipt remembers key the first time and is a no-op afterwards.
// created is true only for the first caller. A replay returns the original
// receipt; reusing the same key for another kind is an error, not a silent
// overwrite, because that would let two different requests share one identity.
// The optional note is stored with the first write and returned on replay.
func (d *DB) RecordReceipt(ctx context.Context, key, kind, payload string, note ...string) (receipt Receipt, created bool, err error) {
	if !validKey(key) || strings.TrimSpace(kind) == "" || len(kind) > 80 {
		return Receipt{}, false, ErrInvalidKey
	}
	noteValue := ""
	if len(note) > 0 {
		if len(note[0]) > 2000 {
			return Receipt{}, false, ErrInvalidKey
		}
		noteValue = note[0]
	}
	now := time.UnixMilli(d.now().UnixMilli()).UTC()
	result, err := d.db.ExecContext(ctx,
		`INSERT INTO receipts(key, kind, payload, created_at, note) VALUES(?, ?, ?, ?, ?) ON CONFLICT(key) DO NOTHING`,
		key, kind, payload, now.UnixMilli(), noteValue)
	if err != nil {
		return Receipt{}, false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Receipt{}, false, err
	}
	if affected == 1 {
		return Receipt{Key: key, Kind: kind, Payload: payload, Note: noteValue, CreatedAt: now}, true, nil
	}
	var existing Receipt
	var stamp int64
	if err = d.db.QueryRowContext(ctx,
		`SELECT key, kind, payload, created_at, note FROM receipts WHERE key = ?`, key).
		Scan(&existing.Key, &existing.Kind, &existing.Payload, &stamp, &existing.Note); err != nil {
		return Receipt{}, false, err
	}
	existing.CreatedAt = time.UnixMilli(stamp).UTC()
	if existing.Kind != kind {
		return existing, false, ErrReceiptKindDrift
	}
	return existing, false, nil
}

// GetReceipt reads one receipt by kind and key.
func (d *DB) GetReceipt(ctx context.Context, kind, key string) (Receipt, bool, error) {
	if !validKey(key) || strings.TrimSpace(kind) == "" || len(kind) > 80 {
		return Receipt{}, false, ErrInvalidKey
	}
	var receipt Receipt
	var stamp int64
	err := d.db.QueryRowContext(ctx,
		`SELECT key, kind, payload, created_at, note FROM receipts WHERE kind = ? AND key = ?`, kind, key).
		Scan(&receipt.Key, &receipt.Kind, &receipt.Payload, &stamp, &receipt.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, err
	}
	receipt.CreatedAt = time.UnixMilli(stamp).UTC()
	return receipt, true, nil
}

// DeleteReceipt removes a receipt so the key may be used again. It is the
// compensation for a request that reserved its idempotency key and then failed
// before the business write completed.
func (d *DB) DeleteReceipt(ctx context.Context, kind, key string) error {
	if !validKey(key) || strings.TrimSpace(kind) == "" || len(kind) > 80 {
		return ErrInvalidKey
	}
	_, err := d.db.ExecContext(ctx, `DELETE FROM receipts WHERE kind = ? AND key = ?`, kind, key)
	return err
}

// PruneReceipts deletes receipts created before the cutoff and reports how many
// rows went away.
func (d *DB) PruneReceipts(ctx context.Context, before time.Time) (int64, error) {
	result, err := d.db.ExecContext(ctx, `DELETE FROM receipts WHERE created_at < ?`, before.UTC().UnixMilli())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Put stores a value under (kind, key), replacing any previous value.
func (d *DB) Put(ctx context.Context, kind, key string, value []byte) error {
	if !validKey(key) || strings.TrimSpace(kind) == "" || len(kind) > 80 {
		return ErrInvalidKey
	}
	_, err := d.db.ExecContext(ctx, `INSERT INTO kv(kind, key, value, updated_at) VALUES(?, ?, ?, ?)
		ON CONFLICT(kind, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		kind, key, value, d.now().UnixMilli())
	return err
}

// Get reads one value; ok is false when it has never been stored.
func (d *DB) Get(ctx context.Context, kind, key string) (value []byte, ok bool, err error) {
	if !validKey(key) {
		return nil, false, ErrInvalidKey
	}
	var stored []byte
	err = d.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE kind = ? AND key = ?`, kind, key).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return stored, true, nil
}

// Delete removes one value and reports whether it existed.
func (d *DB) Delete(ctx context.Context, kind, key string) (bool, error) {
	result, err := d.db.ExecContext(ctx, `DELETE FROM kv WHERE kind = ? AND key = ?`, kind, key)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

// List returns every value of one kind.
func (d *DB) List(ctx context.Context, kind string) (map[string][]byte, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT key, value FROM kv WHERE kind = ?`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var key string
		var value []byte
		if err = rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = append([]byte(nil), value...)
	}
	return out, rows.Err()
}
