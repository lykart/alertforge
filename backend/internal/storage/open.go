package storage

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

const (
	defaultMaxBufferBytes = 64 << 20
	storageSchemaVersion  = 1
)

//go:embed migrations/*.sql
var storageMigrations embed.FS

func Open(ctx context.Context, c Config) (*Store, error) {
	return openWriter(ctx, c, false)
}

func openWriter(ctx context.Context, c Config, gossip bool) (*Store, error) {
	s, err := openStorage(c, false)
	if err != nil {
		return nil, err
	}
	if c.SQLitePath != "" {
		err = migrateStorage(ctx, s.state)
		if err == nil {
			err = s.configureGossipIndex(ctx, gossip)
		}
	} else {
		err = s.Ready(ctx)
		if !c.DisableAutoMigrate && errors.Is(err, errMigrationRequired) {
			err = migrateStorage(ctx, s.state)
		}
	}
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	s.migrateHistory = s.history != s.state && !c.DisableAutoMigrate
	return s, nil
}

func OpenReadOnly(ctx context.Context, c Config) (*Store, error) {
	s, err := openStorage(c, true)
	if err != nil {
		return nil, err
	}
	err = checkSchema(ctx, s.state)
	if err == nil && s.history != s.state {
		err = checkSchema(ctx, s.history)
	}
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func Migrate(ctx context.Context, c Config) error {
	s, err := openStorage(c, false)
	if err != nil {
		return err
	}
	err = migrateStorage(ctx, s.state)
	if err == nil && s.history != s.state {
		err = migrateStorage(ctx, s.history)
	}
	return errors.Join(err, s.Close())
}

func openStorage(c Config, readOnly bool) (*Store, error) {
	if c.SQLitePath == "" && c.PostgresDSN == "" {
		return nil, errors.New("storage requires a SQLite path or PostgreSQL DSN")
	}
	if c.MaxBufferBytes < 0 {
		return nil, errors.New("storage max buffer bytes cannot be negative")
	}
	if c.MaxBufferBytes > 0 && (c.SQLitePath == "" || c.PostgresDSN == "") {
		return nil, errors.New("storage max buffer bytes requires split storage")
	}
	if c.MaxBufferBytes == 0 {
		c.MaxBufferBytes = defaultMaxBufferBytes
	}

	s := &Store{maxBufferBytes: c.MaxBufferBytes, retention: c.Retention, annotations: c.Annotations}
	if err := s.retention.defaults(); err != nil {
		return nil, err
	}
	if c.PostgresDSN != "" {
		config, err := pgx.ParseConfig(c.PostgresDSN)
		if err != nil {
			return nil, errors.New("invalid PostgreSQL DSN")
		}
		if readOnly {
			config.RuntimeParams["default_transaction_read_only"] = "on"
		}
		s.history = stdlib.OpenDB(*config)
		s.history.SetMaxOpenConns(8)
		s.history.SetMaxIdleConns(4)
	}
	if c.SQLitePath != "" {
		var err error
		s.stateDir = filepath.Dir(c.SQLitePath)
		s.state, err = openSQLite(c.SQLitePath, readOnly)
		if err != nil {
			return nil, errors.Join(err, s.Close())
		}
	} else {
		s.state = s.history
	}
	if s.history == nil {
		s.history = s.state
	}
	return s, nil
}

func openSQLite(path string, readOnly bool) (*sql.DB, error) {
	if path == ":memory:" {
		return nil, errors.New("SQLite requires a file path")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve SQLite path: %w", err)
	}
	params := url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(ON)", "journal_mode(WAL)", "synchronous(FULL)"},
		"_txlock": {"immediate"},
	}
	if readOnly {
		// Keep WAL locking: immutable mode can miss uncheckpointed changes.
		params = url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)", "query_only(ON)"}}
	} else if err := os.MkdirAll(filepath.Dir(absolutePath), 0o700); err != nil {
		return nil, fmt.Errorf("create SQLite directory: %w", err)
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(absolutePath), RawQuery: params.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func (s *Store) Close() error {
	var stateErr, historyErr error
	if s.state != nil {
		stateErr = closeStorageDB(s.state)
	}
	if s.history != nil && s.history != s.state {
		historyErr = closeStorageDB(s.history)
	}
	return errors.Join(stateErr, historyErr)
}

func closeStorageDB(db *sql.DB) error {
	err := db.Close()
	if _, postgres := db.Driver().(*stdlib.Driver); postgres && err != nil {
		return errors.New("close PostgreSQL connection pool")
	}
	return err
}

func (s *Store) Ready(ctx context.Context) error {
	if s.stateDir == "" {
		var writable bool
		if err := s.state.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery() AND current_setting('transaction_read_only') = 'off'`).Scan(&writable); err != nil || !writable {
			return postgresStorageError(ctx, "PostgreSQL State requires a writable primary")
		}
	}
	return checkSchema(ctx, s.state)
}

var errMigrationRequired = errors.New("storage migration required")

func checkSchema(ctx context.Context, db *sql.DB) error {
	_, postgres := db.Driver().(*stdlib.Driver)
	if postgres {
		if err := checkPostgresVersion(ctx, db); err != nil {
			return err
		}
	}

	var version int
	// The early preview also used version 1 but lacked the notification counter.
	err := db.QueryRowContext(ctx, `SELECT schema_version FROM storage_meta WHERE singleton = 1 AND last_notification IS NOT NULL`).Scan(&version)
	if err != nil {
		if postgres {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
				return errMigrationRequired
			}
			return postgresStorageError(ctx, "cannot read PostgreSQL storage schema version; check database access and run storage migrations")
		}
		return fmt.Errorf("read SQLite storage schema version: %w", err)
	}
	if postgres && version > 0 && version < storageSchemaVersion {
		return fmt.Errorf("%w: version %d; expected %d", errMigrationRequired, version, storageSchemaVersion)
	}
	if version != storageSchemaVersion {
		return fmt.Errorf("storage schema version %d; expected %d", version, storageSchemaVersion)
	}
	return nil
}

func checkPostgresVersion(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, `SHOW server_version_num`).Scan(&version); err != nil {
		return postgresStorageError(ctx, "cannot read PostgreSQL server version; check database connectivity")
	}
	if version < 170000 {
		return errors.New("storage requires PostgreSQL 17 or newer")
	}
	return nil
}

func postgresStorageError(ctx context.Context, message string) error {
	// Driver and server errors can include credentials from the DSN.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", message, err)
	}
	return errors.New(message)
}

func migrateStorage(ctx context.Context, db *sql.DB) error {
	migrations, err := fs.Sub(storageMigrations, "migrations")
	if err != nil {
		return err
	}
	dialect := goose.DialectSQLite3
	options := []goose.ProviderOption{
		goose.WithDisableGlobalRegistry(true),
		goose.WithSlog(slog.New(slog.DiscardHandler)),
	}
	if _, postgres := db.Driver().(*stdlib.Driver); postgres {
		if err := checkPostgresVersion(ctx, db); err != nil {
			return err
		}
		locker, err := lock.NewPostgresSessionLocker()
		if err != nil {
			return err
		}
		// Goose creates its version table before taking the session lock.
		guard, err := db.BeginTx(ctx, nil)
		if err != nil {
			return postgresStorageError(ctx, "begin PostgreSQL migration guard")
		}
		defer func() { _ = guard.Rollback() }()
		wait, cancel := context.WithTimeout(ctx, 5*time.Minute)
		_, err = guard.ExecContext(wait, `SELECT pg_advisory_xact_lock($1)`, -lock.DefaultLockID)
		cancel()
		if err != nil {
			return postgresStorageError(ctx, "lock PostgreSQL migration guard")
		}
		dialect = goose.DialectPostgres
		options = append(options, goose.WithSessionLocker(locker))
	}
	provider, err := goose.NewProvider(dialect, db, migrations, options...)
	if err != nil {
		return fmt.Errorf("prepare storage migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		if dialect == goose.DialectPostgres {
			return postgresStorageError(ctx, "apply PostgreSQL storage migrations")
		}
		return fmt.Errorf("apply SQLite storage migrations: %w", err)
	}
	return checkSchema(ctx, db)
}
