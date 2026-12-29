// Package store is the panel's persistence layer on top of SQLite.
// Every query is parameterised; SQL is never built from user input.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("conflict")
	ErrExpiryRange = errors.New("expiry outside supported range")
)

type Store struct {
	quotaReached chan struct{}
	db           *sql.DB
	snapshots    *sql.DB
	cipher       *secretCipher
}

func Open(ctx context.Context, path string) (*Store, error) {
	secret, err := loadSecretCipher(path)
	if err != nil {
		return nil, err
	}
	// Keep at most 8 MiB of idle WAL when SQLite reuses it. A reader
	// holding a snapshot can still pin a larger active WAL.
	dsn := path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=journal_size_limit(8388608)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// One connection: SQLite has a single writer anyway, and at our scale
	// serialising access is simpler than handling SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, cipher: secret, quotaReached: make(chan struct{}, 1)}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	changed, err := s.encryptExisting(ctx)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("encrypt stored secrets: %w", err)
	}
	if changed {
		if _, err := db.ExecContext(ctx, `VACUUM`); err != nil {
			db.Close()
			return nil, fmt.Errorf("remove plaintext database pages: %w", err)
		}
		if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			db.Close()
			return nil, fmt.Errorf("clear plaintext WAL: %w", err)
		}
	}
	// VACUUM INTO reads a committed WAL snapshot. Keep its long reads off
	// the single application connection, and serialize simultaneous backups.
	if path != ":memory:" && path != "" {
		s.snapshots, err = sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("open snapshot pool: %w", err)
		}
		s.snapshots.SetMaxOpenConns(1)
		s.snapshots.SetMaxIdleConns(0)
	}
	return s, nil
}

func (s *Store) Close() error {
	if s.snapshots != nil {
		return errors.Join(s.snapshots.Close(), s.db.Close())
	}
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)

	for _, name := range names {
		version := strings.TrimSuffix(name, ".sql")
		var applied int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&applied); err != nil {
			return err
		}
		if applied > 0 {
			continue
		}
		body, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		err = s.inTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, string(body)); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx,
				`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, version, time.Now().Unix())
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	return nil
}

func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func fromUnix(v int64) time.Time { return time.Unix(v, 0).UTC() }

// Snapshot writes a consistent copy of the database to path (which must
// not exist) while the panel keeps running.
func (s *Store) Snapshot(ctx context.Context, path string) error {
	db := s.snapshots
	if db == nil {
		db = s.db
	}
	_, err := db.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
}
