package configx_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/kzw200015/gokit/configx"
	"github.com/kzw200015/gokit/configx/configtest"
	"github.com/kzw200015/gokit/database"
	"github.com/kzw200015/gokit/logger"
	"github.com/kzw200015/gokit/server"
)

type sampleLog struct {
	logger.Config       `mapstructure:",squash"`
	logger.BufferConfig `mapstructure:",squash"`
}

// sampleConfig 故意不实现任何顶层 Normalize/Validate，验证 configx 自动递归调用嵌套/squash 子段的 Normalize 与 Validate。
type sampleConfig struct {
	Server   server.Config   `mapstructure:"server"`
	Log      sampleLog       `mapstructure:"log"`
	Database database.Config `mapstructure:"database"`
}

func sampleDefaults() sampleConfig {
	return sampleConfig{
		Server: server.DefaultConfig(),
		Log: sampleLog{
			Config:       logger.DefaultConfig(),
			BufferConfig: logger.DefaultBufferConfig(),
		},
		Database: database.DefaultConfig(),
	}
}

const sampleDSN = "postgres://localhost/app"

func TestLoadFromEnvAndRecursiveValidation(t *testing.T) {
	t.Setenv("MYAPP_DATABASE_DSN", " "+sampleDSN+"\n")
	t.Setenv("MYAPP_SERVER_WRITE_TIMEOUT", "0")
	t.Setenv("MYAPP_LOG_LEVEL", " DEBUG ")
	t.Setenv("MYAPP_LOG_BUFFER_SIZE", "500")

	cfg, err := configx.Load("", sampleDefaults(), configx.Options{EnvPrefix: "MYAPP"})
	if err != nil {
		t.Fatal(err)
	}

	want := sampleDefaults()
	want.Database.DSN = sampleDSN
	want.Server.WriteTimeout = 0
	want.Log.Level = "debug"
	want.Log.BufferSize = 500
	if diff := cmp.Diff(want, *cfg); diff != "" {
		t.Errorf("Load (-want +got):\n%s", diff)
	}

	// 嵌套子段校验失败时无需顶层转发也会自动拦截
	t.Setenv("MYAPP_LOG_BUFFER_SIZE", "0")
	if _, err := configx.Load("", sampleDefaults(), configx.Options{EnvPrefix: "MYAPP"}); err == nil || !strings.Contains(err.Error(), "buffer_size") {
		t.Errorf("err = %v, want containing buffer_size", err)
	}
}

func TestLoadSupportsMapPointerAndSkippedTag(t *testing.T) {
	type tlsConfig struct {
		Cert string `mapstructure:"cert"`
	}
	type extConfig struct {
		Headers map[string]string `mapstructure:"headers"`
		TLS     *tlsConfig        `mapstructure:"tls"`
		Ignored string            `mapstructure:"-,omitempty"`
	}

	path := filepath.Join(t.TempDir(), "config") // 故意不带 .yaml 后缀
	raw := "headers:\n  x-custom: ok\ntls:\n  cert: /etc/cert.pem\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := configx.Load(path, extConfig{}, configx.Options{EnvPrefix: "EXT"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Headers["x-custom"] != "ok" || got.TLS == nil || got.TLS.Cert != "/etc/cert.pem" {
		t.Fatalf("got = %+v", got)
	}

	// 传入指针类型必须 fail-fast 报错，而非静默跳过校验
	if _, err := configx.Load("", &extConfig{}, configx.Options{}); err == nil {
		t.Error("Load with pointer type should fail")
	}
}

func TestLoadRejectsUnknownKeysAndAllowsExtraKnownKeys(t *testing.T) {
	for _, tt := range []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{"未知子键", "server:\n  unknown_option: 5s\ndatabase:\n  dsn: " + sampleDSN + "\n", "unknown_option"},
		{"顶层未知空值", "unknown_section:\ndatabase:\n  dsn: " + sampleDSN + "\n", "unknown_section"},
		{"顶层未知空映射", "unknown_section: {}\ndatabase:\n  dsn: " + sampleDSN + "\n", "unknown_section"},
		{"子键未知空值", "server:\n  unknown_null:\ndatabase:\n  dsn: " + sampleDSN + "\n", "unknown_null"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tt.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := configx.Load(path, sampleDefaults(), configx.Options{EnvPrefix: "MYAPP"}); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}

	path := filepath.Join(t.TempDir(), "legacy.yaml")
	legacyYAML := "legacy:\n  token: abc\ndatabase:\n  dsn: " + sampleDSN + "\n"
	if err := os.WriteFile(path, []byte(legacyYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := configx.Load(path, sampleDefaults(), configx.Options{
		EnvPrefix:      "MYAPP",
		ExtraKnownKeys: []string{"legacy.token"},
	}); err != nil {
		t.Fatalf("Load with ExtraKnownKeys failed: %v", err)
	}
}

func TestLoadSectionNoExtensionAndUnknownKeyValidation(t *testing.T) {
	t.Setenv("MYAPP_DATABASE_DSN", " "+sampleDSN+" ")
	t.Setenv("MYAPP_DATABASE_CONNECT_TIMEOUT", "45s")
	t.Setenv("MYAPP_SERVER_ADDR", " ")

	// 无扩展名文件（如 k8s Secret 挂载路径）且含无关的非法配置段
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte("server:\n  addr: \"\"\nunknown_section:\n  foo: bar\ndatabase:\n  max_conns: 20\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := configx.LoadSection(path, "database", database.DefaultConfig(), configx.Options{EnvPrefix: "MYAPP"})
	if err != nil {
		t.Fatal(err)
	}
	if got.DSN != sampleDSN || got.MaxConns != 20 || got.ConnectTimeout != 45*time.Second {
		t.Errorf("got = (%q, %d, %v), want (%q, 20, 45s)", got.DSN, got.MaxConns, got.ConnectTimeout, sampleDSN)
	}

	// 目标段内部的未知键必须 fail-fast 报错
	badSectionPath := filepath.Join(t.TempDir(), "bad_section")
	if err := os.WriteFile(badSectionPath, []byte("database:\n  max_conn: 20\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := configx.LoadSection(badSectionPath, "database", database.DefaultConfig(), configx.Options{EnvPrefix: "MYAPP"}); err == nil || !strings.Contains(err.Error(), "database.max_conn") {
		t.Errorf("err = %v, want unknown key database.max_conn", err)
	}

	// 嵌套段名必须 fail-fast 报错
	if _, err := configx.LoadSection("", "a.b", database.DefaultConfig(), configx.Options{EnvPrefix: "MYAPP"}); err == nil {
		t.Error("nested section name should fail")
	}

	t.Setenv("MYAPP_DATABASE_DSN", " ")
	if _, err := configx.LoadSection("", "database", database.DefaultConfig(), configx.Options{EnvPrefix: "MYAPP"}); err == nil || !strings.Contains(err.Error(), "database.dsn") {
		t.Errorf("err = %v, want containing database.dsn", err)
	}
}

func TestAssertExampleSync(t *testing.T) {
	example := `server:
  addr: ":8080"
  graceful_timeout: 10s
  read_timeout: 30s
  read_header_timeout: 5s
  write_timeout: 30s
  idle_timeout: 2m
  max_body_bytes: 1048576

log:
  level: info
  format: json
  buffer_size: 1000

database:
  dsn: ""
  max_conns: 10
  min_conns: 1
  max_conn_lifetime: 1h
  max_conn_idle_time: 30m
  connect_timeout: 10s
  auto_migrate: true
  migrate_timeout: 5m
`
	path := filepath.Join(t.TempDir(), "config.example") // 不依赖 .yaml 扩展名
	if err := os.WriteFile(path, []byte(example), 0o600); err != nil {
		t.Fatal(err)
	}

	configtest.AssertExampleSync(
		t,
		path,
		sampleDefaults(),
		configx.Options{EnvPrefix: "MYAPP"},
		map[string]string{"DATABASE_DSN": sampleDSN},
		func(want *sampleConfig) {
			want.Database.DSN = sampleDSN
		},
	)
}
