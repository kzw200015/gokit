// Package dbtest 为数据库测试提供真实的 PostgreSQL。测试包第一次用到数据库时才懒启动一个 postgres 容器，
// 并对模板库执行一次迁移；每个测试从模板复制出自己的库，互不干扰，可以并行。
//
// 业务项目可集中定义一份 pgcontainer.Config，同时传给 dbtest.New 与 devcmd.Config：
//
//	var PGConfig = pgcontainer.Config{
//		EnvPGDSN:     "APP_TEST_PG_DSN",
//		TemplateName: "app",
//		Migrate:      db.Migrate,
//	}
//	var Default = dbtest.New(PGConfig)
//
// 在 TestMain 中调用 Default.Main(m) 可在所有测试结束后主动清理已启动的容器（本次未用到数据库时不起容器）。
// 要在别处创建连接池时（例如在 testing/synctest 的气泡里），先在外面用 Default.Config(t) 复制出新库，
// 再在气泡里 dbtest.Open(t, cfg)。
//
// 需要 Docker。go test -short 跳过数据库测试；不加 -short 而 Docker 不可用时直接失败。
package dbtest

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/kzw200015/gokit/database"
	"github.com/kzw200015/gokit/database/pgcontainer"
)

type serverState struct {
	ctr          *postgres.PostgresContainer // 仅自启容器时非 nil
	admin        *pgxpool.Pool               // 连到维护库 postgres，用来建库、删库
	baseURL      *url.URL                    // 模板库 DSN 的 URL 表示，复制后替换库名再 ParseConfig
	templateName string
	runPrefix    string // 当前测试进程专属前缀，多包共用同一 PG 实例时避免库名冲突
}

// Suite 持有单个测试进程懒启动的模板库与容器句柄，供包内并发测试复制独立库。
type Suite struct {
	cfg pgcontainer.Config

	once   sync.Once
	server *serverState
	err    error
	seq    atomic.Int64
}

// New 用共享的 pgcontainer.Config 构造数据库测试套件。
func New(cfg pgcontainer.Config) *Suite {
	return &Suite{cfg: cfg.WithDefaults()}
}

// Main 在 TestMain 中调用：运行测试并在结束时清理本次懒启动的容器与连接池。
// 本次若没有测试访问数据库，不会拉起容器。
func (s *Suite) Main(m *testing.M) {
	code := m.Run()
	s.cleanup()
	os.Exit(code)
}

func (s *Suite) cleanup() {
	if s.server == nil {
		return
	}
	if s.server.admin != nil {
		s.server.admin.Close()
	}
	if err := pgcontainer.Terminate(s.server.ctr); err != nil {
		fmt.Fprintln(os.Stderr, "dbtest:", err)
	}
}

func (s *Suite) ensureServer(t testing.TB) *serverState {
	t.Helper()
	s.once.Do(s.initServer)
	if s.err != nil {
		t.Fatalf("dbtest: %v", s.err)
	}
	return s.server
}

func (s *Suite) initServer() {
	ctx := context.Background()
	if s.cfg.EnvPGDSN != "" {
		if dsn := os.Getenv(s.cfg.EnvPGDSN); dsn != "" {
			st, err := buildState(ctx, dsn, nil)
			if err != nil {
				s.err = err
				return
			}
			s.server = st
			return
		}
	}

	ctr, dsn, err := pgcontainer.Start(ctx, s.cfg, 0)
	if err != nil {
		s.err = fmt.Errorf("database tests require Docker; start %s container: %w (use go test -short to skip)", s.cfg.Image, err)
		return
	}
	if err := pgcontainer.MigrateTemplate(ctx, dsn, s.cfg.Migrate); err != nil {
		_ = pgcontainer.Terminate(ctr)
		s.err = err
		return
	}

	st, err := buildState(ctx, dsn, ctr)
	if err != nil {
		_ = pgcontainer.Terminate(ctr)
		s.err = err
		return
	}
	s.server = st
}

func buildState(ctx context.Context, dsn string, ctr *postgres.PostgresContainer) (*serverState, error) {
	baseURL, err := url.Parse(dsn)
	if err != nil || (baseURL.Scheme != "postgres" && baseURL.Scheme != "postgresql") {
		return nil, fmt.Errorf("connection string must be a postgres:// URL")
	}
	parsed, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse connection string: %w", err)
	}
	if parsed.ConnConfig.Database == "" || parsed.ConnConfig.Database == "postgres" {
		return nil, fmt.Errorf("connection string must specify a non-maintenance template database name")
	}

	adminURL := *baseURL
	adminURL.Path = "/postgres"
	adminURL.RawPath = ""
	adminCfg, err := pgxpool.ParseConfig(adminURL.String())
	if err != nil {
		return nil, fmt.Errorf("parse maintenance connection string: %w", err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		return nil, fmt.Errorf("connect maintenance database: %w", err)
	}
	if err := admin.Ping(ctx); err != nil {
		admin.Close()
		return nil, fmt.Errorf("ping maintenance database: %w", err)
	}
	return &serverState{
		ctr:          ctr,
		admin:        admin,
		baseURL:      baseURL,
		templateName: parsed.ConnConfig.Database,
		runPrefix:    strings.ToLower(rand.Text()[:8]),
	}, nil
}

// Config 从模板复制出一个新库，返回连到它的连接配置。
// 需要自己控制连接池在哪里创建、关闭时用它，例如 testing/synctest 的气泡里。-short 时跳过当前测试。
func (s *Suite) Config(t testing.TB) *pgxpool.Config {
	t.Helper()
	if testing.Short() {
		t.Skip("database test skipped in -short mode")
	}
	st := s.ensureServer(t)

	name := fmt.Sprintf("test_%s_%d", st.runPrefix, s.seq.Add(1))
	if _, err := st.admin.Exec(t.Context(), "CREATE DATABASE "+name+" TEMPLATE "+pgx.Identifier{st.templateName}.Sanitize()); err != nil {
		t.Fatalf("dbtest: create database %s: %v", name, err)
	}
	// 自启容器在 TestMain 退出时整体销毁，不逐个 DROP DATABASE；复用外部共享实例时逐测试删库回收空间
	if st.ctr == nil {
		t.Cleanup(func() {
			// t.Context() 在 Cleanup 之前已被取消
			if _, err := st.admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
				t.Errorf("dbtest: drop database %s: %v", name, err)
			}
		})
	}

	// 按新库名重新构造 DSN 再 ParseConfig，使 cfg.ConnString() 与 cfg.ConnConfig.Database 一致：
	// pgxpool.Config.ConnString() 返回 ParseConfig 时的原始串，仅修改 ConnConfig.Database
	// 会导致调用方拿 ConnString() 误连模板库，阻塞并发 CREATE DATABASE ... TEMPLATE。
	u := *st.baseURL
	u.Path = "/" + name
	u.RawPath = ""
	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		t.Fatalf("dbtest: parse config for %s: %v", name, err)
	}
	database.ScanTimesInUTC(cfg)
	return cfg
}

// Pool 从模板复制出一个新库，返回连到它的连接池；测试结束时关闭连接池。
// -short 时跳过当前测试。
func (s *Suite) Pool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	return Open(t, s.Config(t))
}

// Open 按 cfg（来自 Suite.Config）新建连接池，当前测试结束时关闭。
func Open(t testing.TB, cfg *pgxpool.Config) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("dbtest: connect database %s: %v", cfg.ConnConfig.Database, err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// BeginTx 开启测试事务，并在测试结束时自动回滚兜底。
func BeginTx(t testing.TB, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatalf("dbtest: begin tx: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}

// QueryInt 执行只返回一个整数（如 count(*)）的查询。
func QueryInt(t testing.TB, pool *pgxpool.Pool, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("dbtest: %s: %v", sql, err)
	}
	return n
}

// QueryJSON 把 query 的结果 json_agg 成一个数组，每行是以列名为键的对象；没有行时为 []。
// 配合 testutil.AssertJSON 核对表内数据。
func QueryJSON(t testing.TB, pool *pgxpool.Pool, query string) []byte {
	t.Helper()
	var got []byte
	if err := pool.QueryRow(t.Context(), `SELECT coalesce(json_agg(r), '[]') FROM (`+query+`) r`).Scan(&got); err != nil {
		t.Fatalf("dbtest: query %s: %v", query, err)
	}
	return got
}

// HoldRowLock 在独立事务里执行带锁 SQL，返回幂等的回滚释放函数（测试结束时亦自动兜底回滚）。
func HoldRowLock(t testing.TB, pool *pgxpool.Pool, sql string, args ...any) (release func()) {
	t.Helper()
	tx := BeginTx(t, pool)
	if _, err := tx.Exec(t.Context(), sql, args...); err != nil {
		_ = tx.Rollback(context.Background())
		t.Fatalf("dbtest: hold row lock: %v", err)
	}
	return sync.OnceFunc(func() { _ = tx.Rollback(context.Background()) })
}

// WaitLockWaiters 等到当前测试库上有至少 n 个连接阻塞在数据库锁（行锁或咨询锁）上。
// 未就绪时通过服务端 pg_sleep(0.005) 退避：既避免高频空转轰炸 pg_stat_activity，
// 又属于真实网络 I/O 而不依赖 Go 定时器，兼容 testing/synctest 气泡。
func WaitLockWaiters(t testing.TB, pool *pgxpool.Pool, n int) {
	t.Helper()
	const maxAttempts = 1000 // ~5s
	for range maxAttempts {
		var count int
		err := pool.QueryRow(t.Context(), `
			SELECT count(*)
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND wait_event_type = 'Lock'`).Scan(&count)
		if err != nil {
			t.Fatalf("dbtest: query lock waiters: %v", err)
		}
		if count >= n {
			return
		}
		if _, err := pool.Exec(t.Context(), `SELECT pg_sleep(0.005)`); err != nil {
			t.Fatalf("dbtest: sleep while waiting lock waiters: %v", err)
		}
	}
	t.Fatalf("dbtest: timed out waiting for %d lock waiter(s)", n)
}

// WaitForBlockedBy 等到被 holderPID 阻塞的等待连接出现并返回其 PID，避免依赖全局锁等待计数。
func WaitForBlockedBy(t testing.TB, pool *pgxpool.Pool, holderPID uint32) uint32 {
	t.Helper()
	const maxAttempts = 1000 // ~5s
	for range maxAttempts {
		var waiter uint32
		err := pool.QueryRow(t.Context(), `
			SELECT coalesce(min(pid), 0)
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND $1::int = ANY(pg_blocking_pids(pid))`, holderPID).Scan(&waiter)
		if err != nil {
			t.Fatalf("dbtest: query blocked by pid %d: %v", holderPID, err)
		}
		if waiter != 0 {
			return waiter
		}
		if _, err := pool.Exec(t.Context(), `SELECT pg_sleep(0.005)`); err != nil {
			t.Fatalf("dbtest: sleep while waiting blocker pid %d: %v", holderPID, err)
		}
	}
	t.Fatalf("dbtest: timed out waiting for waiter blocked by pid %d", holderPID)
	return 0
}
