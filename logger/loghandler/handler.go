// Package loghandler 提供基于 logger.Buffer 的内存日志查看与清空 HTTP handler。
package loghandler

import (
	"net/http"

	"github.com/kzw200015/gokit/httpx/response"
	"github.com/kzw200015/gokit/logger"
)

// Handler 读取并清空内存日志缓冲。
type Handler struct {
	buf *logger.Buffer
}

// New 构造日志接口处理器；buf 必须非 nil。
func New(buf *logger.Buffer) *Handler {
	if buf == nil {
		panic("loghandler: buffer must not be nil")
	}
	return &Handler{buf: buf}
}

// List 返回内存中当前保存的全部日志（按时间从旧到新）、容量上限、配置级别与已淘汰条数。
func (h *Handler) List(w http.ResponseWriter, _ *http.Request) error {
	return response.OK(w, h.buf.Snapshot())
}

// Clear 清空内存日志缓冲（不影响已输出到 stdout 的日志）。
func (h *Handler) Clear(w http.ResponseWriter, _ *http.Request) error {
	h.buf.Clear()
	return response.OK(w, nil)
}
