package database

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LeaseTableSQL 是 TryLease 所需的标准 PostgreSQL 建表 DDL（可直接放进项目首个 goose 迁移）。
const LeaseTableSQL = `CREATE SEQUENCE lease_tokens;

CREATE TABLE leases (
    key        TEXT PRIMARY KEY,
    token      BIGINT      NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);`

// 应用的长时任务互斥基于 leases 表租约（持锁期间不占连接，兼容 PgBouncer transaction pooling，
// 网络分区时到期即释放，不必等 TCP 超时）：拿锁是一条只在过期后才能接管的 upsert，持有者每 leaseRenewInterval
// 续约一次，leaseTTL 内没有续约就过期，过期按数据库的 now() 判断。
// 业务项目应在自身包内集中登记租约键常量，避免互相冲突。
const (
	leaseTTL             = 30 * time.Second
	leaseRenewInterval   = 10 * time.Second
	leaseQueryTimeout    = 5 * time.Second  // 获取、续约、释放各自的超时
	leaseTxTimeout       = 15 * time.Second // 租约校验事务总超时，小于 TTL，防止持行锁卡死拖垮接管
	leaseIdleInTxTimeout = 5 * time.Second  // 租约校验事务空闲超时，防止 Go 层卡死或网络分区久占行锁
)

// ErrLeaseLost Lease.Context 因租约丢失被取消时的原因（context.Cause）：续约发现租约已被接管，
// 或者续约一直失败，直到本地估计的过期时间。
var ErrLeaseLost = errors.New("lease lost")

const acquireSQL = `
INSERT INTO leases AS l (key, token, expires_at)
VALUES ($1, nextval('lease_tokens'), now() + make_interval(secs => $2))
ON CONFLICT (key) DO UPDATE
SET token      = excluded.token,
    expires_at = excluded.expires_at
WHERE l.expires_at <= now()
RETURNING token`

const renewSQL = `UPDATE leases SET expires_at = now() + make_interval(secs => $3) WHERE key = $1 AND token = $2`

const releaseSQL = `DELETE FROM leases WHERE key = $1 AND token = $2`

const txTimeoutsSQL = `SELECT set_config('transaction_timeout', $1, true), set_config('idle_in_transaction_session_timeout', $2, true)`

// assertSQL 以共享行锁核对当前租约仍归本 token：与 acquireSQL（FOR NO KEY UPDATE）及 releaseSQL（FOR UPDATE）
// 互斥，阻断旧持有者与接管者交叉提交，同时允许同一持有者的多个并发短事务并行提交。
const assertSQL = `SELECT 1 FROM leases WHERE key = $1 AND token = $2 FOR SHARE`

// Lease 拿到的一个租约。持有期间在后台续约，直到 Release；租约丢失时取消 Context。
type Lease struct {
	pool   *pgxpool.Pool
	logger *slog.Logger
	key    string
	token  int64

	ctx         context.Context
	cancel      context.CancelCauseFunc
	cancelRenew context.CancelFunc // Release 或确认失锁时取消续约循环与在途续约请求
	wg          sync.WaitGroup     // 等续约协程退出后再删除租约
	once        sync.Once
}

// TryLease 试拿 key 的租约，不等待：拿到时 ok 为 true，返回的 Lease 在后台续约，用完必须调用 Release；
// 键被别人持有且没有过期时 ok 为 false。
func TryLease(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger, key string) (lease *Lease, ok bool, err error) {
	if pool == nil {
		panic("database: nil pool")
	}
	if logger == nil {
		panic("database: nil logger")
	}
	if key == "" {
		panic("database: empty lease key")
	}
	if err := ctx.Err(); err != nil {
		return nil, false, fmt.Errorf("acquire lease %s: %w", key, err)
	}
	start := time.Now()
	acquireCtx, cancelAcquire := context.WithTimeout(ctx, leaseQueryTimeout)
	defer cancelAcquire()
	var token int64
	err = pool.QueryRow(acquireCtx, acquireSQL, key, leaseTTL.Seconds()).Scan(&token)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("acquire lease %s: %w", key, err)
	}
	// ctx 可能在拿锁 SQL 返回的同一瞬间取消；立即释放刚写入的租约行再报错，
	// 保证调用方不会在已取消上下文里拿到租约，也不会残留到过期才失效的租约行。
	if err := ctx.Err(); err != nil {
		releaseLeaseRow(pool, logger, key, token)
		return nil, false, fmt.Errorf("acquire lease %s: %w", key, err)
	}

	renewCtx, cancelRenew := context.WithCancel(context.Background())
	lease = &Lease{
		pool:        pool,
		logger:      logger,
		key:         key,
		token:       token,
		cancelRenew: cancelRenew,
	}
	lease.ctx, lease.cancel = context.WithCancelCause(ctx)
	lease.wg.Go(func() { lease.renew(renewCtx, start.Add(leaseTTL)) })
	return lease, true, nil
}

// Context 从 TryLease 传入的 ctx 派生：那个 ctx 取消、租约丢失（原因为 ErrLeaseLost）或 Release 之后取消。
// 持锁做的事都用它，租约丢失时随即停下。
func (l *Lease) Context() context.Context { return l.ctx }

// Token 这次拿锁得到的 fencing token。
func (l *Lease) Token() int64 { return l.token }

// AssertInTx 在已开启的短写入事务内设置服务端兜底超时，并以共享行锁核对当前租约仍归本 token。
// 必须放在事务最开头，且事务内不得包含外部网络或文件 IO；租约已被接管时取消租约 Context 与后台续约并返回 ErrLeaseLost。
func (l *Lease) AssertInTx(ctx context.Context, tx pgx.Tx) error {
	batch := &pgx.Batch{}
	batch.Queue(txTimeoutsSQL, pgDuration(leaseTxTimeout), pgDuration(leaseIdleInTxTimeout))
	batch.Queue(assertSQL, l.key, l.token)
	results := tx.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()

	if _, err := results.Exec(); err != nil {
		return fmt.Errorf("set lease tx timeouts %s: %w", l.key, err)
	}
	var one int
	err := results.QueryRow().Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		lost := fmt.Errorf("%w: %s: taken over", ErrLeaseLost, l.key)
		l.cancelRenew()
		l.cancel(lost)
		return lost
	}
	if err != nil {
		return fmt.Errorf("assert lease %s: %w", l.key, err)
	}
	if err := results.Close(); err != nil {
		return fmt.Errorf("finish assert lease %s: %w", l.key, err)
	}
	return nil
}

// InTx 开启事务，先校验租约仍归本 token 并设置服务端事务超时，再执行 fn。
func (l *Lease) InTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := l.AssertInTx(ctx, tx); err != nil {
			return err
		}
		return fn(tx)
	})
}

func pgDuration(d time.Duration) string {
	return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
}

// Release 停止续约、删除租约，取消 Context。用独立的超时 ctx，调用方的 ctx 已经取消时也能释放；
// 释放失败只记日志，租约到时过期。可以重复调用。
func (l *Lease) Release() {
	l.once.Do(func() {
		l.cancelRenew()
		l.wg.Wait()
		l.cancel(nil)
		releaseLeaseRow(l.pool, l.logger, l.key, l.token)
	})
}

func releaseLeaseRow(pool *pgxpool.Pool, logger *slog.Logger, key string, token int64) {
	ctx, cancel := context.WithTimeout(context.Background(), leaseQueryTimeout)
	defer cancel()
	if _, err := pool.Exec(ctx, releaseSQL, key, token); err != nil {
		logger.WarnContext(ctx, "release lease failed", "key", key, "error", err)
	}
}

func (l *Lease) renew(ctx context.Context, deadline time.Time) {
	ticker := time.NewTicker(leaseRenewInterval)
	defer ticker.Stop()
	expired := time.NewTimer(time.Until(deadline))
	defer expired.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-expired.C:
			l.cancel(fmt.Errorf("%w: %s: not renewed before expiry", ErrLeaseLost, l.key))
			return
		case <-ticker.C:
		}

		start := time.Now()
		renewed, err := l.extend(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			l.logger.WarnContext(ctx, "renew lease failed", "key", l.key, "error", err)
		case !renewed:
			l.cancel(fmt.Errorf("%w: %s: taken over", ErrLeaseLost, l.key))
			return
		default:
			expired.Reset(time.Until(start.Add(leaseTTL)))
		}
	}
}

func (l *Lease) extend(parent context.Context) (renewed bool, err error) {
	ctx, cancel := context.WithTimeout(parent, leaseQueryTimeout)
	defer cancel()
	tag, err := l.pool.Exec(ctx, renewSQL, l.key, l.token, leaseTTL.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
