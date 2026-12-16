package cache

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rjp2525/laravel-queue-go/v2/pkg/dialect"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/internal/dbutil"
	"github.com/rjp2525/laravel-queue-go/v2/pkg/phpserialize"
)

// DatabaseStore is Laravel's "database" cache store, the default since
// Laravel 11, on its cache and cache_locks tables.
type DatabaseStore struct {
	db        *sql.DB
	table     string
	lockTable string
	prefix    string
	dialect   dialect.Dialect
	key       string // the quoted "key" column, a reserved word in MySQL
}

// DatabaseOption configures a DatabaseStore.
type DatabaseOption func(*DatabaseStore)

// WithDialect sets the SQL dialect instead of detecting it from the driver.
func WithDialect(d dialect.Dialect) DatabaseOption {
	return func(s *DatabaseStore) { s.dialect = d }
}

// WithTables sets the cache and lock tables (DB_CACHE_TABLE and
// DB_CACHE_LOCK_TABLE), "cache" and "cache_locks" by default.
func WithTables(table, lockTable string) DatabaseOption {
	return func(s *DatabaseStore) { s.table, s.lockTable = table, lockTable }
}

// NewDatabaseStore returns a store on db. prefix is the cache prefix,
// config('cache.prefix'), which is "laravel-cache-" for a Laravel 12 or 13
// app called "Laravel".
func NewDatabaseStore(db *sql.DB, prefix string, opts ...DatabaseOption) (*DatabaseStore, error) {
	s := &DatabaseStore{db: db, table: "cache", lockTable: "cache_locks", prefix: prefix}
	for _, opt := range opts {
		opt(s)
	}
	for _, t := range []string{s.table, s.lockTable} {
		if err := dbutil.ValidateTableName(t); err != nil {
			return nil, fmt.Errorf("cache: %w", err)
		}
	}
	s.dialect = s.dialect.Resolve(db)
	switch s.dialect {
	case dialect.MySQL:
		s.key = "`key`"
	case dialect.SQLServer:
		s.key = "[key]"
	default:
		s.key = `"key"`
	}
	return s, nil
}

func (s *DatabaseStore) q(query string) string {
	return s.dialect.Rebind(strings.ReplaceAll(query, "{key}", s.key))
}

// base64 reports whether values are base64-encoded when they contain a NUL
// byte, which Laravel does on PostgreSQL and SQLite.
func (s *DatabaseStore) base64() bool {
	return s.dialect == dialect.Postgres || s.dialect == dialect.SQLite
}

func (s *DatabaseStore) serialize(value any) (string, error) {
	v, err := phpserialize.Encode(value)
	if err == nil && s.base64() && strings.Contains(v, "\x00") {
		v = base64.StdEncoding.EncodeToString([]byte(v))
	}
	return v, err
}

func (s *DatabaseStore) unserialize(value string) (any, error) {
	if s.base64() && !strings.ContainsAny(value, ":;") {
		b, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return nil, err
		}
		value = string(b)
	}
	return phpserialize.Decode(value)
}

func (s *DatabaseStore) Get(ctx context.Context, key string) (any, error) {
	var (
		value      string
		expiration int64
	)
	err := s.db.QueryRowContext(ctx, s.q(`SELECT value, expiration FROM `+s.table+` WHERE {key} = ?`), s.prefix+key).Scan(&value, &expiration)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cache: get %s: %w", key, err)
	}
	if expiration <= time.Now().Unix() {
		return nil, nil
	}
	return s.unserialize(value)
}

func (s *DatabaseStore) Put(ctx context.Context, key string, value any, ttl time.Duration) error {
	v, err := s.serialize(value)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("cache: put %s: %w", key, err)
	}
	defer func() { _ = tx.Rollback() }() // a no-op after Commit
	// Laravel upserts. Delete and insert does the same on every database.
	if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM `+s.table+` WHERE {key} = ?`), s.prefix+key); err != nil {
		return fmt.Errorf("cache: put %s: %w", key, err)
	}
	if _, err := tx.ExecContext(ctx, s.q(`INSERT INTO `+s.table+` ({key}, value, expiration) VALUES (?, ?, ?)`),
		s.prefix+key, v, time.Now().Unix()+int64(ttl/time.Second)); err != nil {
		return fmt.Errorf("cache: put %s: %w", key, err)
	}
	return tx.Commit()
}

func (s *DatabaseStore) Increment(ctx context.Context, key string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("cache: increment %s: %w", key, err)
	}
	defer func() { _ = tx.Rollback() }() // a no-op after Commit

	var value string
	err = tx.QueryRowContext(ctx, s.q(`SELECT value FROM `+s.table+` WHERE {key} = ?`+s.dialect.LockForUpdate()), s.prefix+key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("cache: increment %s: %w", key, err)
	}
	current, err := s.unserialize(value)
	if err != nil {
		return 0, fmt.Errorf("cache: increment %s: %w", key, err)
	}
	n, ok := toInt(current)
	if !ok {
		return 0, nil
	}
	n++
	v, err := s.serialize(n)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, s.q(`UPDATE `+s.table+` SET value = ? WHERE {key} = ?`), v, s.prefix+key); err != nil {
		return 0, fmt.Errorf("cache: increment %s: %w", key, err)
	}
	return n, tx.Commit()
}

func (s *DatabaseStore) Forget(ctx context.Context, key string) error {
	if _, err := s.db.ExecContext(ctx, s.q(`DELETE FROM `+s.table+` WHERE {key} = ?`), s.prefix+key); err != nil {
		return fmt.Errorf("cache: forget %s: %w", key, err)
	}
	return nil
}

func (s *DatabaseStore) ReleaseLock(ctx context.Context, name, owner string) error {
	query, args := `DELETE FROM `+s.lockTable+` WHERE {key} = ?`, []any{s.prefix + name}
	if owner != "" {
		query += ` AND owner = ?`
		args = append(args, owner)
	}
	if _, err := s.db.ExecContext(ctx, s.q(query), args...); err != nil {
		return fmt.Errorf("cache: release lock %s: %w", name, err)
	}
	return nil
}
