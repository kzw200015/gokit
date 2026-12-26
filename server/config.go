package server

import (
	"errors"
	"strings"
	"time"
)

// Config HTTP 服务配置段，可由应用配置结构体直接组合或嵌入。
type Config struct {
	Addr              string        `mapstructure:"addr"`
	GracefulTimeout   time.Duration `mapstructure:"graceful_timeout"`
	ReadTimeout       time.Duration `mapstructure:"read_timeout"` // 0 表示不限
	ReadHeaderTimeout time.Duration `mapstructure:"read_header_timeout"`
	WriteTimeout      time.Duration `mapstructure:"write_timeout"` // 0 表示不限
	IdleTimeout       time.Duration `mapstructure:"idle_timeout"`
	MaxBodyBytes      int64         `mapstructure:"max_body_bytes"` // 0 表示不限
}

// DefaultConfig 返回面向生产的默认 HTTP 服务配置。
func DefaultConfig() Config {
	return Config{
		Addr:              ":8080",
		GracefulTimeout:   10 * time.Second,
		ReadTimeout:       30 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxBodyBytes:      1 << 20,
	}
}

// Normalize 规整配置值：去掉首尾空白。
func (c *Config) Normalize() {
	c.Addr = strings.TrimSpace(c.Addr)
}

// Validate 校验 HTTP 服务配置。
func (c Config) Validate() error {
	if c.Addr == "" {
		return errors.New("config: server.addr is required")
	}
	if c.GracefulTimeout <= 0 {
		return errors.New("config: server.graceful_timeout must be positive")
	}
	if c.ReadTimeout < 0 {
		return errors.New("config: server.read_timeout must not be negative (0 means no limit)")
	}
	if c.ReadHeaderTimeout < 0 {
		return errors.New("config: server.read_header_timeout must not be negative (0 means no limit)")
	}
	if c.WriteTimeout < 0 {
		return errors.New("config: server.write_timeout must not be negative (0 means no limit)")
	}
	if c.IdleTimeout < 0 {
		return errors.New("config: server.idle_timeout must not be negative (0 means no limit)")
	}
	if c.MaxBodyBytes < 0 {
		return errors.New("config: server.max_body_bytes must not be negative (0 means no limit)")
	}
	return nil
}
