package database

import (
	"errors"
	"strings"
	"time"
)

// Config 数据库连接池与迁移配置段，可由应用配置结构体直接组合或嵌入。
type Config struct {
	DSN             string        `mapstructure:"dsn"`
	MaxConns        int32         `mapstructure:"max_conns"`
	MinConns        int32         `mapstructure:"min_conns"`
	MaxConnLifetime time.Duration `mapstructure:"max_conn_lifetime"`
	MaxConnIdleTime time.Duration `mapstructure:"max_conn_idle_time"`
	ConnectTimeout  time.Duration `mapstructure:"connect_timeout"` // 启动时建立连接池、检查连通性的超时
	AutoMigrate     bool          `mapstructure:"auto_migrate"`    // 启动时是否自动执行未应用的迁移
	MigrateTimeout  time.Duration `mapstructure:"migrate_timeout"` // 执行数据库迁移的超时上限
}

// DefaultConfig 返回面向生产的默认数据库配置（DSN 为空，属必填项）。
func DefaultConfig() Config {
	return Config{
		MaxConns:        10,
		MinConns:        1,
		MaxConnLifetime: time.Hour,
		MaxConnIdleTime: 30 * time.Minute,
		ConnectTimeout:  10 * time.Second,
		AutoMigrate:     true,
		MigrateTimeout:  5 * time.Minute,
	}
}

// Normalize 规整配置值：去掉 DSN 首尾空白。
func (d *Config) Normalize() {
	d.DSN = strings.TrimSpace(d.DSN)
}

// Validate 校验数据库配置。
func (d Config) Validate() error {
	if d.DSN == "" {
		return errors.New("config: database.dsn is required")
	}
	if d.MaxConns < 0 {
		return errors.New("config: database.max_conns must not be negative (0 means the pgx default)")
	}
	if d.MinConns < 0 {
		return errors.New("config: database.min_conns must not be negative")
	}
	if d.MaxConns > 0 && d.MinConns > d.MaxConns {
		return errors.New("config: database.min_conns must not exceed database.max_conns")
	}
	if d.MaxConnLifetime < 0 {
		return errors.New("config: database.max_conn_lifetime must not be negative")
	}
	if d.MaxConnIdleTime < 0 {
		return errors.New("config: database.max_conn_idle_time must not be negative")
	}
	if d.ConnectTimeout <= 0 {
		return errors.New("config: database.connect_timeout must be positive")
	}
	if d.MigrateTimeout <= 0 {
		return errors.New("config: database.migrate_timeout must be positive")
	}
	return nil
}
