// Package health 提供存活探针（Livez）与数据库就绪探针（Readyz）HTTP handler。
package health

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/kzw200015/gokit/httpx/response"
)

// pingTimeout 健康检查等数据库应答的上限。
const pingTimeout = 2 * time.Second

// Pinger 抽象数据库连通性探测（*pgxpool.Pool 直接满足此接口）。
type Pinger interface {
	Ping(ctx context.Context) error
}

// Handler 存活与数据库就绪探针处理器，通常不经过业务鉴权。
type Handler struct {
	db     Pinger
	logger *slog.Logger
}

// NewHandler 构造健康检查处理器；db 与 logger 均必须非 nil。
func NewHandler(db Pinger, logger *slog.Logger) *Handler {
	if db == nil {
		panic("health: nil database pinger")
	}
	if logger == nil {
		panic("health: nil logger")
	}
	return &Handler{db: db, logger: logger}
}

// Check ping 一次数据库，不通时返回错误。
func (h *Handler) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()

	if err := h.db.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

// Livez k8s 的存活探针：进程能处理请求就算存活，不检查数据库等依赖。
func (h *Handler) Livez(w http.ResponseWriter, _ *http.Request) error {
	return response.Text(w, http.StatusOK, "ok")
}

// Readyz k8s 的就绪探针：能连上数据库才接收流量；不通时记错误日志并返回 503。
// 探针只看状态码，响应是纯文本，不用统一的 {code, message, data}。
func (h *Handler) Readyz(w http.ResponseWriter, r *http.Request) error {
	if err := h.Check(r.Context()); err != nil {
		response.LogServerError(h.logger, r, err)
		return response.Text(w, http.StatusServiceUnavailable, "database unavailable")
	}
	return response.Text(w, http.StatusOK, "ok")
}
