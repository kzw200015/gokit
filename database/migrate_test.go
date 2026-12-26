package database_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/kzw200015/gokit/database"
)

func newMigrationProvider(t *testing.T, pool *pgxpool.Pool) *goose.Provider {
	t.Helper()
	opts := testMigrateOpts()
	sqlDB := stdlib.OpenDBFromPool(pool)
	provider, err := goose.NewProvider(
		goose.DialectPostgres,
		sqlDB,
		opts.FS,
		goose.WithAllowOutofOrder(true),
		goose.WithGoMigrations(opts.GoMigrations...),
	)
	if err != nil {
		_ = sqlDB.Close()
		t.Fatalf("create provider: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	return provider
}

// TestMigrateDownAndUp 验证 SQL 与 Go 迁移均可完整回滚到 0 再重新升回最新版本。
func TestMigrateDownAndUp(t *testing.T) {
	t.Parallel()
	pool := testDB.Pool(t)
	ctx := t.Context()
	provider := newMigrationProvider(t, pool)

	latest, err := provider.GetDBVersion(ctx)
	if err != nil {
		t.Fatalf("GetDBVersion: %v", err)
	}
	if latest != 2 {
		t.Fatalf("latest version = %d, want 2", latest)
	}

	if _, err := provider.DownTo(ctx, 0); err != nil {
		t.Fatalf("DownTo(0): %v", err)
	}
	if err := database.Migrate(ctx, pool, discard, testMigrateOpts()); err != nil {
		t.Fatalf("Migrate back to latest: %v", err)
	}

	got, err := provider.GetDBVersion(ctx)
	if err != nil {
		t.Fatalf("GetDBVersion after re-migrate: %v", err)
	}
	if got != latest {
		t.Fatalf("version after re-migrate = %d, want %d", got, latest)
	}
}

// TestMigrateAllowsOutOfOrder 验证库里已有更高时间戳版本时，早于该版本的未执行迁移仍会被补跑。
func TestMigrateAllowsOutOfOrder(t *testing.T) {
	t.Parallel()
	pool := testDB.Pool(t)
	ctx := t.Context()
	provider := newMigrationProvider(t, pool)

	latest, err := provider.GetDBVersion(ctx)
	if err != nil {
		t.Fatalf("GetDBVersion: %v", err)
	}
	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("Down: %v", err)
	}

	const futureVersion int64 = 99991231235959
	if _, err := pool.Exec(ctx, `INSERT INTO goose_db_version (version_id, is_applied) VALUES ($1, true)`, futureVersion); err != nil {
		t.Fatalf("seed future migration version: %v", err)
	}

	if err := database.Migrate(ctx, pool, discard, testMigrateOpts()); err != nil {
		t.Fatalf("Migrate with out-of-order pending migration: %v", err)
	}

	var applied bool
	if err := pool.QueryRow(ctx, `SELECT is_applied FROM goose_db_version WHERE version_id = $1`, latest).Scan(&applied); err != nil {
		t.Fatalf("query version %d status: %v", latest, err)
	}
	if !applied {
		t.Errorf("version %d is_applied = false, want true", latest)
	}
}
