// Package devcmd 提供后端跨平台开发任务入口（run/build/migrate/migration/sqlc/schema/generate/lint/fmt/test/tidy）。
// 业务项目的 cmd/dev/main.go 只需传入与 dbtest 共享的 pgcontainer.Config 并调用 devcmd.Main(cfg)。
package devcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/kzw200015/gokit/database/pgcontainer"
)

// Config 配置项目相关的目录、共享数据库容器配置与入口路径；未设置的字段自动取常规默认值。
type Config struct {
	// PG 临时 PostgreSQL 容器与迁移配置，建议与业务项目的 dbtest.New 共享同一份变量，避免 EnvPGDSN 等配置漂移。
	PG pgcontainer.Config
	// TestMaxConns test 子命令共享 PG 容器的最大连接数（默认 1000）。
	TestMaxConns int
	// TestEnv 可选，在 dev test 启动共享 PG 容器并行期间准备项目额外的测试依赖（如 Redis 容器），
	// 返回要注入 go test 的环境变量（KEY=VALUE）与测试结束后的清理函数（可为 nil）。
	TestEnv func(ctx context.Context) (env []string, cleanup func(), err error)
	// ServerPkg 服务端入口包路径（默认 "./cmd/server"）。
	ServerPkg string
	// BinaryName build / run 生成的二进制文件名（默认 "server"，Windows 下自动加 .exe）。
	BinaryName string
	// DefaultConfig 未传配置参数且未设 CONFIG 环境变量时的默认配置路径（默认 "configs/config.yaml"）。
	DefaultConfig string
	// MigrationsDir goose 迁移目录（默认 "db/migrations"）。
	MigrationsDir string
	// SchemaPath schema 子命令导出的全量 DDL 路径（默认 "db/schema.sql"）。
	SchemaPath string
}

func (c Config) withDefaults() Config {
	c.PG = c.PG.WithDefaults()
	if c.PG.EnvPGDSN == "" {
		c.PG.EnvPGDSN = "APP_TEST_PG_DSN"
	}
	if c.TestMaxConns <= 0 {
		c.TestMaxConns = 1000
	}
	if c.ServerPkg == "" {
		c.ServerPkg = "./cmd/server"
	}
	if c.BinaryName == "" {
		c.BinaryName = "server"
	}
	if c.DefaultConfig == "" {
		c.DefaultConfig = filepath.Join("configs", "config.yaml")
	}
	if c.MigrationsDir == "" {
		c.MigrationsDir = filepath.Join("db", "migrations")
	}
	if c.SchemaPath == "" {
		c.SchemaPath = filepath.Join("db", "schema.sql")
	}
	return c
}

func (c Config) usageText() string {
	return fmt.Sprintf(`用法：go run ./cmd/dev <command> [args...]

命令：
  run [config]         编译并启动服务（默认 CONFIG=%s）
  build                编译二进制到 %s
  migrate [config]     执行未应用的数据库迁移后退出（仅需数据库配置）
  generate             改了迁移之后：同步 sqlc 代码和 %s（需要 Docker）
  sqlc                 重新生成 sqlc 代码
  schema               在临时 postgres 容器跑迁移并导出 %s（需要 Docker）
  migration <name>     在 %s 下新建 goose SQL 迁移文件
  lint                 执行 golangci-lint 检查
  fmt                  格式化 Go 代码
  test [args...]       起共享临时 PG 容器跑 go test（默认 ./...，需要 Docker）
  tidy                 整理 Go 模块依赖
`, c.DefaultConfig, c.serverBinary(), c.SchemaPath, c.SchemaPath, c.MigrationsDir)
}

// Main 作为 cmd/dev 的 main 入口运行并在失败时以对应退出码退出进程。
func Main(cfg Config) {
	if err := Run(cfg, os.Args[1:]); err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			if code := exitErr.ExitCode(); code >= 0 {
				os.Exit(code)
			}
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Run 按 args 执行对应的开发子命令。
func Run(cfg Config, args []string) error {
	cfg = cfg.withDefaults()
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(cfg.usageText())
		return nil
	}

	origWD, err := os.Getwd()
	if err != nil {
		return err
	}
	if err := chdirModuleRoot(); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd, rest := args[0], args[1:]
	switch cmd {
	case "build":
		return cfg.cmdBuild(ctx)
	case "run":
		return cfg.cmdRun(ctx, origWD, rest)
	case "migrate":
		return cfg.cmdMigrate(ctx, origWD, rest)
	case "migration":
		return cfg.cmdMigration(ctx, rest)
	case "sqlc":
		return cmdSQLC(ctx)
	case "schema":
		return cfg.cmdSchema(ctx)
	case "generate":
		return cfg.cmdGenerate(ctx)
	case "lint":
		return cmdLint(ctx)
	case "fmt":
		return cmdFmt(ctx)
	case "test":
		return cfg.cmdTest(ctx, rest)
	case "tidy":
		return runCmd(ctx, nil, "go", "mod", "tidy")
	default:
		return fmt.Errorf("unknown command: %s\n\n%s", cmd, cfg.usageText())
	}
}

func chdirModuleRoot() error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return os.Chdir(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return errors.New("go.mod not found: run from the backend module directory")
		}
		dir = parent
	}
}

func (c Config) resolveConfig(origWD string, args []string) string {
	if len(args) > 0 && args[0] != "" {
		if filepath.IsAbs(args[0]) {
			return args[0]
		}
		return filepath.Join(origWD, args[0])
	}
	if envCfg := os.Getenv("CONFIG"); envCfg != "" {
		if filepath.IsAbs(envCfg) {
			return envCfg
		}
		return filepath.Join(origWD, envCfg)
	}
	return c.DefaultConfig
}

func (c Config) serverBinary() string {
	name := c.BinaryName
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		name += ".exe"
	}
	return filepath.Join("bin", name)
}

func (c Config) cmdBuild(ctx context.Context) error {
	return runCmd(ctx, nil, "go", "build", "-o", c.serverBinary(), c.ServerPkg)
}

func (c Config) cmdRun(ctx context.Context, origWD string, args []string) error {
	if err := c.cmdBuild(ctx); err != nil {
		return err
	}
	return execReplace(ctx, c.serverBinary(), []string{"-config", c.resolveConfig(origWD, args)})
}

func (c Config) cmdMigrate(ctx context.Context, origWD string, args []string) error {
	return runCmd(ctx, nil, "go", "run", c.ServerPkg, "-migrate-only", "-config", c.resolveConfig(origWD, args))
}

func (c Config) cmdMigration(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return errors.New("usage: go run ./cmd/dev migration <migration_name>")
	}
	version, err := gooseVersion(ctx)
	if err != nil {
		return err
	}
	return runCmd(ctx, nil, "go", "run", "github.com/pressly/goose/v3/cmd/goose@"+version, "-dir", c.MigrationsDir, "create", args[0], "sql")
}

func gooseVersion(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{.Version}}", "github.com/pressly/goose/v3").Output()
	if err != nil {
		return "", fmt.Errorf("resolve goose version: %w", err)
	}
	version := strings.TrimSpace(string(out))
	if version == "" {
		return "", errors.New("resolve goose version: github.com/pressly/goose/v3 version is empty")
	}
	return version, nil
}

func cmdSQLC(ctx context.Context) error {
	return runCmd(ctx, nil, "sqlc", "generate")
}

func (c Config) cmdGenerate(ctx context.Context) error {
	if err := cmdSQLC(ctx); err != nil {
		return err
	}
	return c.cmdSchema(ctx)
}

func cmdLint(ctx context.Context) error {
	return runCmd(ctx, nil, "golangci-lint", "run", "./...")
}

func cmdFmt(ctx context.Context) error {
	return runCmd(ctx, nil, "golangci-lint", "fmt", "./...")
}

func runCmd(ctx context.Context, extraEnv []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	return cmd.Run()
}
