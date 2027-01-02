package app

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"

	"go.uber.org/fx"

	"9router/proxy/internal/config"
	"9router/proxy/internal/db"
	"9router/proxy/internal/handlers/dashboard"
	"9router/proxy/internal/log"
	"9router/proxy/internal/translator"
)

// DatabaseModule handles database initialization and provides *sql.DB and *db.Repo.
var DatabaseModule = fx.Module("database",
	fx.Provide(
		ProvideDatabase,
		ProvideRepo,
	),
	// An Invoke, not a Provide: the migration produces no value, it is a
	// startup side effect. As a Provide it would be rejected for returning
	// only an error.
	fx.Invoke(MigrateVault),
)

// ProvideDatabase initializes the global SQLite database and registers an OnStop lifecycle hook to close it cleanly.
func ProvideDatabase(lc fx.Lifecycle, cfg *config.Config) (*sql.DB, error) {
	if err := db.InitGlobalDatabase(cfg.DatabasePath); err != nil {
		return nil, fmt.Errorf("database init: %w", err)
	}

	conn, err := db.GetConnection()
	if err != nil {
		return nil, fmt.Errorf("database connect: %w", err)
	}

	// Upstream core schema bootstrap (fresh .9router): create the shared
	// tables/indexes when absent, backfill missing columns, and seed the
	// minimal rows. Idempotent — existing user data is never touched.
	// Best-effort like leases below: a shared test binary may hand us a
	// connection bound to a removed temp file (global singleton); a dead
	// connection is a test artifact, not a production schema failure.
	if err := db.EnsureCoreSchema(conn); err != nil {
		_, statErr := conn.Exec("SELECT 1")
		if statErr == nil {
			return nil, fmt.Errorf("database schema: %w", err)
		}
	}
	// The schema bootstrap is the first write, so this is where SQLite creates
	// the -wal and -shm sidecars. They carry the process umask rather than the
	// 0600 OpenDatabase set, and they hold the same page images as the main
	// file — the same plaintext credentials. Re-assert the modes now that they
	// exist.
	db.RestrictSQLiteModes(filepath.Dir(cfg.DatabasePath), cfg.DatabasePath)

	// Best-effort: a row stuck on a provider id the catalog dropped should
	// not block startup, it should just keep failing the way it already was.
	if err := db.MigrateLegacyProviderIDs(conn); err != nil {
		log.Warn("db", "legacy provider id migration failed", "error", err)
	}
	// Move an operator-created OpenAI-compatible NanoGPT node onto the native
	// provider (connections, combos, and stale custom node cleanup).
	if err := db.MigrateNanoGPTCompatibleNode(conn); err != nil {
		log.Warn("db", "nanogpt compatible node migration failed", "error", err)
	}

	// Seed singleton default search-combo and fetch-combo when absent.
	if err := db.EnsureDefaultWebCombos(conn); err != nil {
		log.Warn("db", "default web combos seed failed", "error", err)
	}

	// Cross-process lease table for upstream coordination (Freebuff
	// sessions, future scopes). Idempotent: no-op when already present,
	// invisible to dashboards that do not know the table. Best-effort:
	// a shared test binary may hand us a connection bound to a removed
	// temp file (global singleton); leases then simply stay unavailable.
	if err := db.EnsureUpstreamLeases(conn); err != nil {
		_, statErr := conn.Exec("SELECT 1")
		if statErr == nil {
			return nil, fmt.Errorf("database leases: %w", err)
		}
	}

	lc.Append(fx.Hook{
		OnStop: func(ctx context.Context) error {
			return conn.Close()
		},
	})

	return conn, nil
}

// ProvideRepo provides *db.Repo using the database connection.
//
// A master key that is missing, malformed or belongs to other data stops the
// start. Running without it would store new credentials in the clear, or lock
// the operator out of a database it cannot read.
func ProvideRepo(lc fx.Lifecycle, conn *sql.DB, cfg *config.Config) (*db.Repo, error) {
	repo := db.NewRepo(conn)
	if err := repo.AttachVault(context.Background(), vaultDataDir(cfg)); err != nil {
		if _, dead := conn.Exec("SELECT 1"); dead == nil {
			return nil, fmt.Errorf("credential vault: %w", err)
		}
	}
	// G26: hydrate thought signatures from SQLite so a signature written before
	// a restart is still replayable on the next tool turn. Fail-open — a broken
	// database only leaves the store process-local, exactly as it was before.
	translator.SetThoughtSignaturePersistence(repo)
	// G3094: same for Claude signed thinking turns (encrypted thinkingCache
	// tier, 7-day TTL). Fail-open for the same reason.
	translator.SetClaudeThinkingPersistence(repo)
	// Land any pending per-key request counts on a clean stop. This hook is
	// appended after ProvideDatabase's, so fx runs it before the connection
	// closes. Best-effort: a failed flush only undercounts the bookkeeping.
	lc.Append(fx.Hook{
		OnStop: func(ctx context.Context) error {
			repo.FlushAllApiKeyUsage()
			repo.FlushAllJailbreakUsage()
			return nil
		},
	})
	return repo, nil
}

func vaultDataDir(cfg *config.Config) string {
	if cfg != nil && strings.TrimSpace(cfg.DataDir) != "" {
		return cfg.DataDir
	}
	if cfg != nil && cfg.DatabasePath != "" && !strings.Contains(cfg.DatabasePath, "://") {
		dir := filepath.Dir(cfg.DatabasePath)
		if filepath.Base(dir) == "db" {
			return filepath.Dir(dir)
		}
		return dir
	}
	return config.ResolveDataDir()
}

// MigrateVault seals any credential still stored in plaintext.
//
// It is a separate provider so it runs after ProvideRepo — the Repo is what
// carries the vault — and before the server starts accepting traffic, so a
// connection is never dispatched with a half-migrated credential.
//
// Failure is not fatal: a row it cannot seal keeps working in plaintext, which
// is better than a gateway that refuses to start.
func MigrateVault(repo *db.Repo, cfg *config.Config) error {
	ctx := context.Background()
	hashed, err := repo.HashPlaintextApiKeys(ctx)
	if err != nil {
		log.Warn("apikeys", "gateway keys still stored in plaintext", "error", err)
	} else if hashed > 0 {
		log.Info("apikeys", "gateway keys hashed in place; clients keep using the same keys", "count", hashed)
	}
	result, err := repo.MigratePlaintextCredentials(ctx)
	if err != nil {
		log.Warn("vault", "plaintext credential migration skipped", "error", err)
	} else if result.Sealed > 0 || len(result.Skipped) > 0 {
		log.Info("vault", "credential migration complete", "sealed", result.Sealed, "skipped", len(result.Skipped))
	}
	stored, err := repo.SealStoredSecrets(ctx)
	if err != nil {
		log.Warn("vault", "some stored secrets are still in plaintext", "error", err)
	} else if stored > 0 {
		log.Info("vault", "stored secrets encrypted in place", "count", stored)
	}
	if err := dashboard.SealBackupFiles(repo.Vault(), vaultDataDir(cfg)); err != nil {
		log.Warn("vault", "some backups on disk are still readable", "error", err)
	}
	if (hashed > 0 || result.Sealed > 0 || stored > 0) && !strings.Contains(cfg.DatabasePath, "://") {
		if err := repo.ScrubDeletedSecrets(ctx); err != nil {
			log.Warn("vault", "old plaintext may remain in free pages of the database file", "error", err)
		}
	}
	return nil
}
