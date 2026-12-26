// Package logger 基于标准库 slog 构建日志、上下文属性注入与可选的内存环形日志缓冲。
package logger

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
)

// Config 日志基础配置段，可由应用配置结构体直接组合或嵌入。
type Config struct {
	Level  string `mapstructure:"level"`  // debug | info | warn | error
	Format string `mapstructure:"format"` // text | json
}

// DefaultConfig 返回面向生产的默认日志配置（info + json）。
func DefaultConfig() Config {
	return Config{
		Level:  "info",
		Format: "json",
	}
}

// Normalize 规整配置值：去掉首尾空白并统一为小写。
func (c *Config) Normalize() {
	c.Level = strings.ToLower(strings.TrimSpace(c.Level))
	c.Format = strings.ToLower(strings.TrimSpace(c.Format))
}

// Validate 校验日志级别与格式。
func (c Config) Validate() error {
	switch c.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("config: invalid log.level %q (must be debug, info, warn, or error)", c.Level)
	}
	switch c.Format {
	case "text", "json":
	default:
		return fmt.Errorf("config: invalid log.format %q (must be text or json)", c.Format)
	}
	return nil
}

// BufferConfig 内存环形日志缓冲配置段；需要 Web 日志页的应用可通过 mapstructure:",squash" 组合到 log 段下。
type BufferConfig struct {
	BufferSize int `mapstructure:"buffer_size"` // 内存中保留的最近日志条数上限，至少 1
}

// DefaultBufferConfig 返回默认的内存日志缓冲配置（1000 条）。
func DefaultBufferConfig() BufferConfig {
	return BufferConfig{BufferSize: 1000}
}

// Validate 校验内存日志缓冲容量。
func (c BufferConfig) Validate() error {
	if c.BufferSize < 1 {
		return errors.New("config: log.buffer_size must be at least 1")
	}
	return nil
}

// New 根据已校验配置创建输出到 os.Stdout 的 logger（不修改全局 slog.Default，需全局默认时由调用方显式 slog.SetDefault）。
// cfg.Level 或 cfg.Format 非法时直接 panic（fail-fast）。
func New(cfg Config) *slog.Logger {
	return NewWithWriter(os.Stdout, cfg)
}

// NewWithWriter 根据已校验配置创建输出到 w 的 logger；w 为 nil 或 cfg 非法时直接 panic。
func NewWithWriter(w io.Writer, cfg Config) *slog.Logger {
	return newLogger(w, cfg, nil)
}

// NewWithBuffer 根据已校验配置创建 logger 与定长内存日志缓冲，同时输出到 os.Stdout 和内存缓冲
// （不修改全局 slog.Default）。capacity 必须至少为 1。
func NewWithBuffer(cfg Config, capacity int) (*slog.Logger, *Buffer) {
	return NewWithBufferWriter(os.Stdout, cfg, capacity)
}

// NewWithBufferWriter 同 NewWithBuffer，可自定义文本/JSON 日志输出目标 w。
func NewWithBufferWriter(w io.Writer, cfg Config, capacity int) (*slog.Logger, *Buffer) {
	level := mustParseLevel(cfg.Level)
	buf := NewBuffer(capacity, level)
	return newLogger(w, cfg, buf), buf
}

func newLogger(w io.Writer, cfg Config, buf *Buffer) *slog.Logger {
	if w == nil {
		panic("logger: nil writer")
	}
	level := mustParseLevel(cfg.Level)
	opts := &slog.HandlerOptions{Level: level}

	var h slog.Handler
	switch strings.ToLower(strings.TrimSpace(cfg.Format)) {
	case "json":
		h = slog.NewJSONHandler(w, opts)
	case "text":
		h = slog.NewTextHandler(w, opts)
	default:
		panic(fmt.Sprintf("logger: invalid format %q (must be text or json)", cfg.Format))
	}
	// NewContextHandler 包在最外层，保证 WithAttrs 注入的字段（如 request_id）同时写入输出流与内存缓冲。
	if buf != nil {
		h = slog.NewMultiHandler(h, buf.Handler())
	}
	return slog.New(NewContextHandler(h))
}

type attrsKey struct{}

// WithAttrs 把日志字段放进 context，经 NewContextHandler 输出的带 context 日志都会带上它们。
func WithAttrs(ctx context.Context, attrs ...slog.Attr) context.Context {
	existing, _ := ctx.Value(attrsKey{}).([]slog.Attr)
	return context.WithValue(ctx, attrsKey{}, slices.Concat(existing, attrs))
}

// contextHandler 把 WithAttrs 放进 context 的字段写入日志。
type contextHandler struct {
	slog.Handler
}

// NewContextHandler 包装 h，让它输出 WithAttrs 放进 context 的字段。
func NewContextHandler(h slog.Handler) slog.Handler {
	return contextHandler{Handler: h}
}

func (h contextHandler) Handle(ctx context.Context, record slog.Record) error {
	if ctx != nil {
		if attrs, _ := ctx.Value(attrsKey{}).([]slog.Attr); len(attrs) > 0 {
			// slog.Handler 契约要求追加属性前必须 Clone，避免污染与其他 handler 共享的底层数组。
			record = record.Clone()
			record.AddAttrs(attrs...)
		}
	}
	return h.Handler.Handle(ctx, record)
}

func (h contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return contextHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h contextHandler) WithGroup(name string) slog.Handler {
	return contextHandler{Handler: h.Handler.WithGroup(name)}
}

func mustParseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		panic(fmt.Sprintf("logger: invalid level %q (must be debug, info, warn, or error)", s))
	}
}
