// Package pgcontainer 提供不依赖标准库 testing 的临时 PostgreSQL 容器启停与模板库迁移能力，
// 供 database/dbtest 与 devcmd 共同复用，避免非测试二进制传递引入 testing 的命令行标志。
package pgcontainer

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tclog "github.com/testcontainers/testcontainers-go/log"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/kzw200015/gokit/database"
)

const (
	// DefaultImage 默认测试数据库镜像（与 database 的 transaction_timeout 要求 PostgreSQL 17+ 对齐）。
	DefaultImage = "postgres:18"
	// DefaultTemplateName 默认模板库名。
	DefaultTemplateName = "app"
	// DefaultMaxConns 默认容器最大连接数。
	DefaultMaxConns = 500
)

// MigrateFunc 对已连通的模板库执行项目迁移。
type MigrateFunc func(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) error

// Config 描述一套项目级测试数据库容器配置；在项目内集中定义一次，同时传给 dbtest.New 与 devcmd.Config，
// 避免 EnvPGDSN、TemplateName、Image、Migrate 在两处配置漂移。
type Config struct {
	// EnvPGDSN 指向外部共享测试模板库 DSN 的环境变量名（例如 "APP_TEST_PG_DSN"）。
	EnvPGDSN string
	// TemplateName 自启容器时创建的模板库名，留空默认 DefaultTemplateName。
	TemplateName string
	// Image 容器镜像，留空默认 DefaultImage。
	Image string
	// MaxConns 自启容器的最大连接数，<= 0 时默认 DefaultMaxConns。
	MaxConns int
	// Migrate 对模板库执行迁移的函数。
	Migrate MigrateFunc
}

// WithDefaults 补齐未设置的默认镜像、模板库名与最大连接数。
func (c Config) WithDefaults() Config {
	if c.Image == "" {
		c.Image = DefaultImage
	}
	if c.TemplateName == "" {
		c.TemplateName = DefaultTemplateName
	}
	if c.MaxConns <= 0 {
		c.MaxConns = DefaultMaxConns
	}
	return c
}

// Start 启动一个临时 PostgreSQL 容器（启用 tmpfs 与测试向调优参数），返回容器句柄与指向模板库的 DSN。
// maxConns > 0 时覆盖 cfg.MaxConns；出错时自动清理已创建的容器。
func Start(ctx context.Context, cfg Config, maxConns int) (*postgres.PostgresContainer, string, error) {
	cfg = cfg.WithDefaults()
	if maxConns > 0 {
		cfg.MaxConns = maxConns
	}
	ctr, err := postgres.Run(ctx, cfg.Image,
		testcontainers.WithLogger(tclog.NewNoopLogger()),
		postgres.WithDatabase(cfg.TemplateName),
		testcontainers.WithTmpfs(map[string]string{"/var/lib/postgresql": "rw"}),
		// 追加在模块默认的 -c fsync=off 之后：
		// - 并行的测试各有连接池，默认的 100 个连接不够用；
		// - 一次性测试容器无需崩溃恢复与后台清理，关闭同步提交、整页写和 autovacuum 减少 I/O 争抢。
		testcontainers.WithCmdArgs(
			"-c", fmt.Sprintf("max_connections=%d", cfg.MaxConns),
			"-c", "synchronous_commit=off",
			"-c", "full_page_writes=off",
			"-c", "autovacuum=off",
		),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return nil, "", fmt.Errorf("start %s: %w", cfg.Image, err)
	}
	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return nil, "", fmt.Errorf("get connection string: %w", err)
	}
	return ctr, dsn, nil
}

// MigrateTemplate 与服务启动走同一条路径迁移模板库，完成后立即关闭连接：模板库上有连接时不能被复制。
func MigrateTemplate(ctx context.Context, dsn string, migrate MigrateFunc) error {
	if migrate == nil {
		return nil
	}
	discard := slog.New(slog.DiscardHandler)
	template, err := database.Connect(ctx, database.Config{DSN: dsn}, discard)
	if err != nil {
		return fmt.Errorf("connect template database: %w", err)
	}
	err = migrate(ctx, template, discard)
	template.Close()
	if err != nil {
		return fmt.Errorf("migrate template database: %w", err)
	}
	return nil
}

// Terminate 终止容器；ctr 为 nil 时无操作。
func Terminate(ctr testcontainers.Container) error {
	if ctr == nil {
		return nil
	}
	return testcontainers.TerminateContainer(ctr)
}
