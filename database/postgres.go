// Package database 负责 PostgreSQL（要求 PostgreSQL 17+，使用原生 transaction_timeout）的连接池与自动迁移
// （goose 的表锁保证多实例只有一个执行迁移）、长时任务租约（leases 表，见 TryLease 与 lease.go）、
// 业务短写事务的事务级咨询锁（lock.go），以及数据库错误的判断（IsUniqueViolation、IsCheckViolation）。
// 临时容器启停在子包 pgcontainer，数据库测试套件在子包 dbtest。
package database

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// 全局连接池兜底超时：仅在 DSN 未显式指定时生效，防普通事务或网络分区久占连接/锁。
	// transaction_timeout 需要 PostgreSQL 17+，默认对齐 migrate_timeout（5m），租约写事务另经 lease.AssertInTx 局部收紧。
	defaultTxTimeout       = 5 * time.Minute
	defaultIdleInTxTimeout = 10 * time.Second
)

// UTCPtr 把可空时间转成 UTC；SQL 的 json_agg 绕过 ScanTimesInUTC，解码后用它遵循同样的响应时区契约。
func UTCPtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	return new(value.UTC())
}

// ScanTimesInUTC 让连接池把 timestamptz 一律解码成 UTC 的 time.Time。
// 若 cfg.AfterConnect 已有钩子，先执行原有钩子再注册 timestamptz 编解码器。
//
// pgx 默认按 time.Local 解码：诸如 9999-12-31T23:59:59Z 在东时区会变成 10000 年，
// 而 time.Time 的 JSON 只能表示 0..9999 年，直接导致序列化 500。统一按 UTC 解码后由前端按本地时区展示。
func ScanTimesInUTC(cfg *pgxpool.Config) {
	prev := cfg.AfterConnect
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if prev != nil {
			if err := prev(ctx, conn); err != nil {
				return err
			}
		}
		conn.TypeMap().RegisterType(&pgtype.Type{
			Name:  "timestamptz",
			OID:   pgtype.TimestamptzOID,
			Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC},
		})
		return nil
	}
}

// Connect 创建连接池并检查连通性（要求 PostgreSQL 17+），总时限 cfg.ConnectTimeout（0 表示不限，供内部测试工具使用），
// 不执行迁移（见 Migrate）。用完由调用方关闭。
func Connect(ctx context.Context, cfg Config, logger *slog.Logger) (*pgxpool.Pool, error) {
	if logger == nil {
		panic("database: nil logger")
	}
	poolCfg, err := pgxpool.ParseConfig(cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse database dsn: %w", err)
	}
	ScanTimesInUTC(poolCfg)
	setDefaultRuntimeParam(poolCfg.ConnConfig.RuntimeParams, "transaction_timeout", pgDuration(defaultTxTimeout))
	setDefaultRuntimeParam(poolCfg.ConnConfig.RuntimeParams, "idle_in_transaction_session_timeout", pgDuration(defaultIdleInTxTimeout))
	if cfg.MaxConns > 0 {
		poolCfg.MaxConns = cfg.MaxConns
	}
	if cfg.MinConns > 0 {
		poolCfg.MinConns = cfg.MinConns
	}
	if cfg.MaxConnLifetime > 0 {
		poolCfg.MaxConnLifetime = cfg.MaxConnLifetime
	}
	if cfg.MaxConnIdleTime > 0 {
		poolCfg.MaxConnIdleTime = cfg.MaxConnIdleTime
	}

	if cfg.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.ConnectTimeout)
		defer cancel()
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	connCfg := pool.Config().ConnConfig
	logger.InfoContext(ctx, "database connected", "host", connCfg.Host, "port", connCfg.Port, "database", connCfg.Database)
	return pool, nil
}

func setDefaultRuntimeParam(params map[string]string, key, value string) {
	if _, ok := params[key]; !ok {
		params[key] = value
	}
}
