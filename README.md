# gokit

Go 后端基础设施库（`net/http` + `chi/v5` · `pgx/v5` · `goose` · `viper` · `slog` · `testcontainers` · PostgreSQL 17+），沉淀多项目共用的稳定机制，避免在业务仓库与脚手架之间复制粘贴导致漂移。

## 包一览

- `httpx/apierr`：统一 API 错误类型 `*Error`、通用 HTTP 错误集与 `CodeOK`/`CodeFail`
- `httpx/response`：统一 JSON 信封 `{code, message, data}`、纯文本/二进制/裸 JSON 响应与 `LogServerError`
- `httpx/request`：显式路径/查询参数解析、`BindJSON` 与流式 multipart 文件上传校验（`ReadFiles` / `ReadOptionalFiles`）
- `pagination`：通用分页参数与泛型分页结果 `Page[T]`
- `background`：进程内后台任务中心管理器 `Manager`（`Add` / `Go`）、两阶段同步启动 `Start[T]`、`Periodic` 与可唤醒等待原语 `Waker`
- `logger`：`slog` 初始化（`New`/`NewWithWriter`）、context 字段注入（`NewContextHandler`/`WithAttrs`）、`BufferConfig` 与定长环形内存日志缓冲 `Buffer`
- `logger/loghandler`：基于 `logger.Buffer` 的内存日志查看与清空 HTTP handler
- `configx`（及测试辅助 `configx/configtest`）：基于 `viper` 的结构体驱动配置加载、递归 `Normalize`/`Validate`、环境变量覆盖、严格 YAML 未知键校验（支持放行遗留键、map/指针字段与无扩展名文件）及 `config.example.yaml` 同步断言
- `server`：`chi/v5` HTTP 管道、`Mount` 路由挂载、`request_id`、脱敏请求日志、`BodyLimit`、全局错误出口、SPA 静态资源托管与优雅关闭
- `database`：`pgxpool` 连接池（要求 PostgreSQL 17+，UTC 解码 `timestamptz`、默认服务端 `transaction_timeout`）、goose 表锁迁移（支持 SQL 与 Go 迁移）、`leases` 表分布式租约（附 `LeaseTableSQL`）、事务级双 int4 咨询锁与 PostgreSQL 约束错误判断
- `database/pgcontainer`：不依赖 `testing` 的临时 PostgreSQL 容器启停与模板迁移配置 `Config`，供 `dbtest` 与 `devcmd` 共享同一份配置源
- `database/dbtest`：基于 `postgres:18` 模板库并行隔离的数据库测试套件 `Suite`、`QueryInt` 与并发锁测试原语
- `health`：存活探针（`Livez`）与数据库就绪探针（`Readyz`）HTTP handler
- `testutil`：JSON 语义断言（保留大整数精度）、HTTP 契约测试辅助、`FakeTransport` 回放桩、`LockedBuffer`、`Logger`/`SlogTo`、`StartBackground` 与 `Static[T]`
- `devcmd`：跨平台开发任务 CLI（`run`/`build`/`migrate`/`migration`/`sqlc`/`schema`/`generate`/`lint`/`fmt`/`test`/`tidy`），不依赖 `testing`
- `archtest`：通用领域三层（`handler` → `service` → `dao`）依赖边界 AST 守护测试（含 `ForbidLocalInfra` 防本地漂移开关）

## 常用命令

```sh
go test -short -race ./...   # 跳过数据库测试
go test -race ./...          # 完整测试（需要 Docker）
golangci-lint run ./...      # 静态检查
golangci-lint fmt ./...      # 格式化
```
