# AGENTS.md

`github.com/kzw200015/gokit` 是多项目共享的 Go 后端基础设施库（包一览见 `README.md`）。

## 常用命令

```sh
go test -short -race ./...     # 跳过数据库容器测试
go test -race -count=1 ./...   # 完整测试（含真实 postgres:18 容器，需要 Docker）
golangci-lint run ./...        # 静态检查（v2）
golangci-lint fmt ./...        # 格式化（gofumpt + goimports）
```

## 设计与演进红线

- **严守基础设施边界**：只沉淀跨项目共用的稳定机制（HTTP 管道、配置、日志、并发、数据库、测试与架构守护），绝不引入具体业务的领域术语、错误文案、租约键或锁命名空间常量；业务侧按需自行定义并在入口装配。
- **严守依赖洁净度（由根包 `arch_test.go` 强制守护）**：
  - 所有运行时生产包（`httpx/*`、`pagination`、`background`、`logger`、`logger/loghandler`、`configx`、`server`、`database`、`health`）严禁导入 `testing`、`testcontainers`、`testutil`、`dbtest`、`pgcontainer`、`devcmd`、`archtest`、`configtest`。
  - 非测试工具包（`devcmd`、`database/pgcontainer`）严禁导入 `testing` 或 `database/dbtest`，避免非测试二进制被注入 `-test.*` 标志。
  - `httpx/apierr`、`background`、`logger` 仅允许依赖 Go 标准库；`server` 不依赖数据库或 `configx`；`database` 不依赖 HTTP 层、`viper` 或 `configx`。
- **最小化且正交的导出面**：
  - 不提供重复导出、别名包装或没有真实调用方的配置开关/扩展点；API 能通过接口/回调注入时绝不硬编码策略。
  - 配置结构各包自治：每个运行时组件持有自身的 `Config`、`DefaultConfig()`、`Normalize()`、`Validate()`，由 `configx` 递归驱动。
- **Fail-Fast 与零静默回退**：非法参数、无效配置、不支持的格式一律直接报错，不在下游静默降级或填充默认值；敏感配置校验错误禁止回显原值。
- **兼容性与变更要求**：
  - 本库是各业务仓库的第一方基础库，收到上游业务仓反馈的缺陷或 API 摩擦时，从根因重构解决，不靠叠加特殊分支打补丁。
  - 每个 bug 修复或边界收紧必须附带可复现的回归测试；涉及数据库租约（`leases`）或事务级咨询锁（`AdvisoryLock`）语义变更时，必须在真实 PostgreSQL（17+）下补充多事务并发测试。
  - 不兼容的导出 API 变更需在 commit message 和 `README.md` 中明确标明影响与迁移方式。

## 提交约定

Conventional Commits，中文描述，例如 `fix(database): 修正咨询锁负数键哈希冲突`。
