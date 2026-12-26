package database_test

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kzw200015/gokit/database"
	"github.com/kzw200015/gokit/database/dbtest"
)

const (
	testLockClassA database.LockNamespace = 101
	testLockClassB database.LockNamespace = 102
)

func TestAdvisoryLockMatrix(t *testing.T) {
	t.Parallel()

	key := database.NewLockKey(testLockClassA)

	t.Run("shared locks are compatible", func(t *testing.T) {
		t.Parallel()
		pool := testDB.Pool(t)
		tx1 := dbtest.BeginTx(t, pool)
		tx2 := dbtest.BeginTx(t, pool)

		if err := database.AdvisoryLock(t.Context(), tx1, database.LockShared, key); err != nil {
			t.Fatalf("tx1 shared lock: %v", err)
		}
		if err := database.AdvisoryLock(t.Context(), tx2, database.LockShared, key); err != nil {
			t.Fatalf("tx2 shared lock: %v", err)
		}
	})

	exclusive := func(ctx context.Context, tx pgx.Tx) error {
		return database.AdvisoryLock(ctx, tx, database.LockExclusive, key)
	}
	shared := func(ctx context.Context, tx pgx.Tx) error {
		return database.AdvisoryLock(ctx, tx, database.LockShared, key)
	}

	blockingCases := []struct {
		name      string
		first     func(context.Context, pgx.Tx) error
		second    func(context.Context, pgx.Tx) error
		endTx     func(pgx.Tx, context.Context) error
		endAction string
	}{
		{"exclusive blocks shared until commit", exclusive, shared, pgx.Tx.Commit, "commit"},
		{"shared blocks exclusive until rollback", shared, exclusive, pgx.Tx.Rollback, "rollback"},
		{"exclusive blocks exclusive until commit", exclusive, exclusive, pgx.Tx.Commit, "commit"},
	}
	for _, tc := range blockingCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pool := testDB.Pool(t)
			tx1 := dbtest.BeginTx(t, pool)
			if err := tc.first(t.Context(), tx1); err != nil {
				t.Fatalf("tx1 lock: %v", err)
			}

			acquired := make(chan error, 1)
			go func() {
				acquired <- pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
					return tc.second(t.Context(), tx)
				})
			}()

			dbtest.WaitForBlockedBy(t, pool, tx1.Conn().PgConn().PID())
			if err := tc.endTx(tx1, t.Context()); err != nil {
				t.Fatalf("tx1 %s: %v", tc.endAction, err)
			}
			if err := <-acquired; err != nil {
				t.Fatalf("tx2 lock: %v", err)
			}
		})
	}
}

func TestAdvisoryLockIsolationAndDynamicKeys(t *testing.T) {
	t.Parallel()

	t.Run("rejects non-positive namespace and empty named key", func(t *testing.T) {
		t.Parallel()
		pool := testDB.Pool(t)
		tx := dbtest.BeginTx(t, pool)
		if err := database.AdvisoryLock(t.Context(), tx, database.LockExclusive, database.NewLockKey(0, 1)); err == nil {
			t.Fatal("expected error for zero namespace")
		}
		if err := database.AdvisoryLock(t.Context(), tx, database.LockExclusive, database.NewNamedLockKey(testLockClassA, "")); err == nil {
			t.Fatal("expected error for empty named lock key")
		}
	})

	t.Run("same namespace isolates global, zero, negative, positive and huge IDs across concurrent txs", func(t *testing.T) {
		t.Parallel()
		keys := []database.LockKey{
			database.NewLockKey(testLockClassA),
			database.NewLockKey(testLockClassA, 0),
			database.NewLockKey(testLockClassA, -1),
			database.NewLockKey(testLockClassA, -2),
			database.NewLockKey(testLockClassA, 1),
			database.NewLockKey(testLockClassA, 2),
			database.NewLockKey(testLockClassA, math.MaxInt64),
			database.NewLockKey(testLockClassA, 1, 2),
		}
		// pgxpool 默认 MaxConns = max(4, NumCPU)，在 4 核 CI 上同时持有 8 个事务会耗尽连接池。
		cfg := testDB.Config(t)
		cfg.MaxConns = int32(len(keys))
		pool := dbtest.Open(t, cfg)
		// 不同事务并发持有排他锁且配短 lock_timeout：只要任意两个键发生 objid 碰撞就会立刻 55P03 失败。
		for _, k := range keys {
			tx := dbtest.BeginTx(t, pool)
			if _, err := tx.Exec(t.Context(), `SET LOCAL lock_timeout = '100ms'`); err != nil {
				t.Fatal(err)
			}
			if err := database.AdvisoryLock(t.Context(), tx, database.LockExclusive, k); err != nil {
				t.Fatalf("lock %s collided with another key in same namespace: %v", k, err)
			}
		}
	})

	t.Run("namespaces isolate identical single, composite and named keys", func(t *testing.T) {
		t.Parallel()
		pool := testDB.Pool(t)
		tx1 := dbtest.BeginTx(t, pool)
		tx2 := dbtest.BeginTx(t, pool)

		for _, id := range []int64{-1, 0, 7, math.MaxInt64} {
			if err := database.AdvisoryLock(t.Context(), tx1, database.LockExclusive, database.NewLockKey(testLockClassA, id)); err != nil {
				t.Fatalf("classA lock(%d): %v", id, err)
			}
			if err := database.AdvisoryLock(t.Context(), tx2, database.LockExclusive, database.NewLockKey(testLockClassB, id)); err != nil {
				t.Fatalf("classB lock(%d): %v", id, err)
			}
		}

		if err := database.AdvisoryLock(t.Context(), tx1, database.LockExclusive,
			database.NewLockKey(testLockClassA, 1, 2),
			database.NewNamedLockKey(testLockClassA, "order:abc"),
		); err != nil {
			t.Fatalf("classA dynamic locks: %v", err)
		}
		if err := database.AdvisoryLock(t.Context(), tx2, database.LockExclusive,
			database.NewLockKey(testLockClassB, 1, 2),
			database.NewNamedLockKey(testLockClassB, "order:abc"),
		); err != nil {
			t.Fatalf("classB dynamic locks: %v", err)
		}
	})

	t.Run("same named key serializes while different named key proceeds", func(t *testing.T) {
		t.Parallel()
		pool := testDB.Pool(t)
		tx1 := dbtest.BeginTx(t, pool)
		txOther := dbtest.BeginTx(t, pool)

		keyA := database.NewNamedLockKey(testLockClassA, "sync:tenant-1")
		keyB := database.NewNamedLockKey(testLockClassA, "sync:tenant-2")
		if err := database.AdvisoryLock(t.Context(), tx1, database.LockExclusive, keyA); err != nil {
			t.Fatalf("tx1 lock: %v", err)
		}
		if err := database.AdvisoryLock(t.Context(), txOther, database.LockExclusive, keyB); err != nil {
			t.Fatalf("txOther lock: %v", err)
		}

		acquired := make(chan error, 1)
		go func() {
			acquired <- pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
				return database.AdvisoryLock(t.Context(), tx, database.LockExclusive, keyA)
			})
		}()

		dbtest.WaitForBlockedBy(t, pool, tx1.Conn().PgConn().PID())
		if err := tx1.Commit(t.Context()); err != nil {
			t.Fatalf("tx1 commit: %v", err)
		}
		if err := <-acquired; err != nil {
			t.Fatalf("tx2 lock: %v", err)
		}
	})
}

func TestAdvisoryLockBatchOrdersByPGKey(t *testing.T) {
	t.Parallel()
	// 单正整数 2 与 10 的 objID 分别为 2 与 10，批量加锁必先取 2 再等 10，且去重重复键。
	low := database.NewLockKey(testLockClassA, 2)
	high := database.NewLockKey(testLockClassA, 10)
	pool := testDB.Pool(t)
	holder := dbtest.BeginTx(t, pool)
	batch := dbtest.BeginTx(t, pool)
	probe := dbtest.BeginTx(t, pool)

	if err := database.AdvisoryLock(t.Context(), holder, database.LockExclusive, high); err != nil {
		t.Fatal(err)
	}
	batchDone := make(chan error, 1)
	go func() {
		batchDone <- database.AdvisoryLock(t.Context(), batch, database.LockExclusive, high, low, low)
	}()
	dbtest.WaitForBlockedBy(t, pool, holder.Conn().PgConn().PID())

	if _, err := probe.Exec(t.Context(), `SET LOCAL lock_timeout = '100ms'`); err != nil {
		t.Fatal(err)
	}
	err := database.AdvisoryLock(t.Context(), probe, database.LockShared, low)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "55P03" {
		t.Errorf("earlier resource must already be protected, got %v", err)
	}
	if err := holder.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-batchDone; err != nil {
		t.Fatal(err)
	}
}

func TestIsCheckViolation(t *testing.T) {
	t.Parallel()
	pool := testDB.Pool(t)

	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `CREATE TEMP TABLE check_violation_probe (v INT CHECK (v > 0)) ON COMMIT DROP`); err != nil {
			return err
		}
		_, err := tx.Exec(t.Context(), `INSERT INTO check_violation_probe (v) VALUES (0)`)
		return err
	})
	if !database.IsCheckViolation(err) {
		t.Fatalf("IsCheckViolation(%v) = false, want true", err)
	}
	if database.IsCheckViolation(errors.New("plain error")) {
		t.Error("IsCheckViolation(plain) = true, want false")
	}
}
