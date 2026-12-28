package database_test

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/kzw200015/gokit/database"
	"github.com/kzw200015/gokit/database/dbtest"
	"github.com/kzw200015/gokit/database/pgcontainer"
)

var testMigrationsFS = fstest.MapFS{
	"00001_create_leases.sql": {
		Data: []byte("-- +goose Up\n" + database.LeaseTableSQL + "\n-- +goose Down\nDROP TABLE leases;\nDROP SEQUENCE lease_tokens;\n"),
	},
}

var testGoMigrations = []*goose.Migration{
	goose.NewGoMigration(
		2,
		&goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `CREATE TABLE go_migrated_probe (id INT PRIMARY KEY)`)
			return err
		}},
		&goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DROP TABLE go_migrated_probe`)
			return err
		}},
	),
}

func testMigrateOpts() database.MigrateOptions {
	return database.MigrateOptions{
		FS:           testMigrationsFS,
		GoMigrations: testGoMigrations,
	}
}

var testDB = dbtest.New(pgcontainer.Config{
	EnvPGDSN:     "GOKIT_TEST_PG_DSN",
	TemplateName: "gokit_test",
	Migrate: func(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
		return database.Migrate(ctx, pool, log, testMigrateOpts())
	},
})

func TestMain(m *testing.M) { testDB.Main(m) }

var discard = slog.New(slog.DiscardHandler)

const (
	keyA = "test_a"
	keyB = "test_b"
)

func tryLease(t *testing.T, pool *pgxpool.Pool, key string) (*database.Lease, bool) {
	t.Helper()
	lease, ok, err := database.TryLease(t.Context(), pool, discard, key)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Cleanup(lease.Release)
	}
	return lease, ok
}

func leaseTest(t *testing.T, f func(t *testing.T, pool *pgxpool.Pool)) {
	t.Helper()
	cfg := testDB.Config(t)
	synctest.Test(t, func(t *testing.T) {
		f(t, dbtest.Open(t, cfg))
	})
}

func TestTryLease(t *testing.T) {
	t.Parallel()
	pool := testDB.Pool(t)

	first, ok := tryLease(t, pool, keyA)
	if !ok {
		t.Fatal("第一次应拿到")
	}
	if got := pool.Stat().AcquiredConns(); got != 0 {
		t.Errorf("持有租约时占用 %d 个连接，want 0", got)
	}
	if _, ok := tryLease(t, pool, keyA); ok {
		t.Error("租约被占用时不应拿到")
	}
	if _, ok := tryLease(t, pool, keyB); !ok {
		t.Error("不同的键互不影响")
	}

	first.Release()
	if err := first.Context().Err(); err == nil {
		t.Error("释放后 Context 应已取消")
	}
	first.Release()
	second, ok := tryLease(t, pool, keyA)
	if !ok {
		t.Fatal("释放后应能再次拿到")
	}
	if second.Token() <= first.Token() {
		t.Errorf("token = %d，应大于上一次的 %d", second.Token(), first.Token())
	}
}

func TestLeaseRenews(t *testing.T) {
	t.Parallel()
	leaseTest(t, func(t *testing.T, pool *pgxpool.Pool) {
		lease, _ := tryLease(t, pool, keyA)
		exec(t, pool, `UPDATE leases SET expires_at = now() + interval '1 second'`)

		time.Sleep(11 * time.Second)
		var left time.Duration
		if err := pool.QueryRow(t.Context(), `SELECT expires_at - now() FROM leases`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left < 20*time.Second {
			t.Errorf("续约后剩余 %v，want 接近 30 秒", left)
		}
		if err := lease.Context().Err(); err != nil {
			t.Errorf("续约成功时 Context 被取消：%v", err)
		}
	})
}

func TestLeaseTakenOver(t *testing.T) {
	t.Parallel()
	leaseTest(t, func(t *testing.T, pool *pgxpool.Pool) {
		old, _ := tryLease(t, pool, keyA)
		exec(t, pool, `UPDATE leases SET expires_at = now() - interval '1 second'`)
		current, ok := tryLease(t, pool, keyA)
		if !ok {
			t.Fatal("过期的租约应能被接管")
		}
		if current.Token() <= old.Token() {
			t.Errorf("接管得到的 token = %d，应大于原来的 %d", current.Token(), old.Token())
		}

		<-old.Context().Done()
		if cause := context.Cause(old.Context()); !errors.Is(cause, database.ErrLeaseLost) || !strings.Contains(cause.Error(), "taken over") {
			t.Errorf("Cause = %v，want 已被接管", cause)
		}
		old.Release()
		if _, ok := tryLease(t, pool, keyA); ok {
			t.Error("原持有者释放后，接管者的租约不应被删掉")
		}
		if err := current.Context().Err(); err != nil {
			t.Errorf("接管者的 Context 被取消：%v", err)
		}
	})
}

func TestLeaseRenewFails(t *testing.T) {
	t.Parallel()
	leaseTest(t, func(t *testing.T, pool *pgxpool.Pool) {
		lease, _ := tryLease(t, pool, keyA)
		exec(t, pool, `ALTER TABLE leases RENAME TO leases_gone`)

		time.Sleep(25 * time.Second)
		if err := lease.Context().Err(); err != nil {
			t.Fatalf("还没到过期时间就取消了：%v", err)
		}
		<-lease.Context().Done()
		if cause := context.Cause(lease.Context()); !errors.Is(cause, database.ErrLeaseLost) || !strings.Contains(cause.Error(), "not renewed") {
			t.Errorf("Cause = %v，want 没能续约", cause)
		}
		exec(t, pool, `ALTER TABLE leases_gone RENAME TO leases`)
	})
}

func TestLeaseParentCanceled(t *testing.T) {
	t.Parallel()
	pool := testDB.Pool(t)
	ctx, cancel := context.WithCancel(t.Context())
	lease, ok, err := database.TryLease(ctx, pool, discard, keyA)
	if err != nil || !ok {
		t.Fatalf("TryLease = %v, %v", ok, err)
	}
	cancel()
	if lease.Context().Err() == nil {
		t.Error("传入的 ctx 取消后 Context 应已取消")
	}
	if _, ok := tryLease(t, pool, keyA); ok {
		t.Error("Release 之前租约应仍被持有")
	}
	lease.Release()
	if _, ok := tryLease(t, pool, keyA); !ok {
		t.Error("Release 之后应能拿到")
	}
}

func TestLeaseAssertInTx(t *testing.T) {
	t.Parallel()
	pool := testDB.Pool(t)
	old, ok := tryLease(t, pool, keyA)
	if !ok {
		t.Fatal("初次拿租约应成功")
	}

	var beforeTxTimeout, beforeIdleTimeout string
	if err := pool.QueryRow(t.Context(), `SHOW transaction_timeout`).Scan(&beforeTxTimeout); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SHOW idle_in_transaction_session_timeout`).Scan(&beforeIdleTimeout); err != nil {
		t.Fatal(err)
	}
	var txTimeout, idleTimeout string
	if err := old.InTx(old.Context(), func(tx pgx.Tx) error {
		if err := tx.QueryRow(old.Context(), `SHOW transaction_timeout`).Scan(&txTimeout); err != nil {
			return err
		}
		return tx.QueryRow(old.Context(), `SHOW idle_in_transaction_session_timeout`).Scan(&idleTimeout)
	}); err != nil {
		t.Fatalf("持锁期 InTx 失败：%v", err)
	}
	if txTimeout != "15s" || idleTimeout != "5s" {
		t.Fatalf("事务局部超时 = %q / %q，want 15s / 5s", txTimeout, idleTimeout)
	}
	var poolTxTimeout, poolIdleTimeout string
	if err := pool.QueryRow(t.Context(), `SHOW transaction_timeout`).Scan(&poolTxTimeout); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SHOW idle_in_transaction_session_timeout`).Scan(&poolIdleTimeout); err != nil {
		t.Fatal(err)
	}
	if poolTxTimeout != beforeTxTimeout || poolIdleTimeout != beforeIdleTimeout {
		t.Fatalf("局部超时污染连接池：%q / %q，want %q / %q", poolTxTimeout, poolIdleTimeout, beforeTxTimeout, beforeIdleTimeout)
	}

	entered := make(chan struct{}, 2)
	releaseBoth := make(chan struct{})
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			errs <- old.InTx(old.Context(), func(pgx.Tx) error {
				entered <- struct{}{}
				<-releaseBoth
				return nil
			})
		}()
	}
	<-entered
	<-entered
	close(releaseBoth)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("同持有者并发 InTx 失败：%v", err)
		}
	}

	exec(t, pool, `UPDATE leases SET expires_at = now() - interval '1 second'`)
	inTx := make(chan struct{})
	releaseTx := make(chan struct{})
	txDone := make(chan error, 1)
	go func() {
		txDone <- old.InTx(old.Context(), func(pgx.Tx) error {
			close(inTx)
			<-releaseTx
			return nil
		})
	}()
	<-inTx

	type takeoverResult struct {
		lease *database.Lease
		ok    bool
		err   error
	}
	taken := make(chan takeoverResult, 1)
	go func() {
		l, ok, err := database.TryLease(t.Context(), pool, discard, keyA)
		taken <- takeoverResult{l, ok, err}
	}()
	dbtest.WaitLockWaiters(t, pool, 1)

	close(releaseTx)
	if err := <-txDone; err != nil {
		t.Fatalf("持锁事务提交失败：%v", err)
	}
	res := <-taken
	if res.err != nil || !res.ok {
		t.Fatalf("事务提交后接管失败：%v, %v", res.ok, res.err)
	}
	t.Cleanup(res.lease.Release)
	if res.lease.Token() <= old.Token() {
		t.Fatalf("接管 token = %d，应大于 %d", res.lease.Token(), old.Token())
	}

	if err := old.Context().Err(); err != nil {
		t.Fatalf("预期尚未到达续约检查点，Context 已提前取消：%v", err)
	}
	called := false
	err := old.InTx(old.Context(), func(pgx.Tx) error {
		called = true
		return nil
	})
	if !errors.Is(err, database.ErrLeaseLost) {
		t.Fatalf("失锁后 InTx err = %v，want ErrLeaseLost", err)
	}
	if called {
		t.Fatal("失锁后不应执行事务回调")
	}
	if cause := context.Cause(old.Context()); !errors.Is(cause, database.ErrLeaseLost) {
		t.Fatalf("失锁后 Context cause = %v，want ErrLeaseLost", cause)
	}
}

func TestConnectDefaultTimeouts(t *testing.T) {
	t.Parallel()
	cfg := testDB.Config(t)
	dsn := cfg.ConnString()

	pool, err := database.Connect(t.Context(), database.Config{DSN: dsn}, discard)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if got := pool.Config().ConnConfig.Database; got != cfg.ConnConfig.Database {
		t.Fatalf("connected database = %q，want %q", got, cfg.ConnConfig.Database)
	}

	var txTimeout, idleTimeout string
	if err := pool.QueryRow(t.Context(), `SHOW transaction_timeout`).Scan(&txTimeout); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `SHOW idle_in_transaction_session_timeout`).Scan(&idleTimeout); err != nil {
		t.Fatal(err)
	}
	if txTimeout != "5min" || idleTimeout != "10s" {
		t.Fatalf("默认超时 = %q / %q，want 5min / 10s", txTimeout, idleTimeout)
	}

	overrideDSN := dsn + "&transaction_timeout=30s&idle_in_transaction_session_timeout=2s"
	if !strings.Contains(dsn, "?") {
		overrideDSN = dsn + "?transaction_timeout=30s&idle_in_transaction_session_timeout=2s"
	}
	overridePool, err := database.Connect(t.Context(), database.Config{DSN: overrideDSN}, discard)
	if err != nil {
		t.Fatal(err)
	}
	defer overridePool.Close()

	if err := overridePool.QueryRow(t.Context(), `SHOW transaction_timeout`).Scan(&txTimeout); err != nil {
		t.Fatal(err)
	}
	if err := overridePool.QueryRow(t.Context(), `SHOW idle_in_transaction_session_timeout`).Scan(&idleTimeout); err != nil {
		t.Fatal(err)
	}
	if txTimeout != "30s" || idleTimeout != "2s" {
		t.Fatalf("DSN 覆盖后超时 = %q / %q，want 30s / 2s", txTimeout, idleTimeout)
	}
}

func TestTryLeaseCanceledContextDoesNotAcquire(t *testing.T) {
	t.Parallel()
	pool := testDB.Pool(t)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	lease, ok, err := database.TryLease(ctx, pool, discard, keyA)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消 ctx TryLease err = %v，want context.Canceled", err)
	}
	if ok || lease != nil {
		t.Fatalf("已取消 ctx TryLease = (%v, %v)，want (nil, false)", lease, ok)
	}
	if got := dbtest.QueryInt(t, pool, `SELECT count(*) FROM leases WHERE key = $1`, keyA); got != 0 {
		t.Fatalf("已取消 ctx 不应写入租约行，got %d", got)
	}
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}
