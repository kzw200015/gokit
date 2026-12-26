package gokit_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const kitModule = "github.com/kzw200015/gokit"

// TestKitDependencyBoundaries 守护 gokit 自身的包依赖洁净度：
//   - 所有运行时生产包绝不导入 testing、testcontainers、testutil、dbtest、pgcontainer、devcmd、archtest、configtest
//   - 非测试工具包（devcmd、database/pgcontainer）绝不导入 testing 或 database/dbtest（避免非测试二进制被注入 -test.* 标志）
//   - httpx/apierr、background、logger 仅依赖 Go 标准库
//   - server 不依赖数据库（pgx、database）或 configx
//   - database 不依赖 HTTP 层（httpx、server、chi）、viper 或 configx
func TestKitDependencyBoundaries(t *testing.T) {
	t.Parallel()

	prodDirs := []string{
		"httpx/apierr",
		"httpx/response",
		"httpx/request",
		"pagination",
		"background",
		"logger",
		"logger/loghandler",
		"configx",
		"server",
		"database",
		"health",
	}
	nonTestingToolDirs := []string{"devcmd", "database/pgcontainer"}
	stdlibOnlyDirs := []string{"httpx/apierr", "background", "logger"}

	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		relDir := filepath.ToSlash(filepath.Dir(path))
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if slices.Contains(prodDirs, relDir) {
				if imp == "testing" ||
					strings.HasPrefix(imp, "testing/") ||
					strings.HasPrefix(imp, "github.com/testcontainers/") ||
					strings.HasPrefix(imp, kitModule+"/testutil") ||
					strings.HasPrefix(imp, kitModule+"/database/dbtest") ||
					strings.HasPrefix(imp, kitModule+"/database/pgcontainer") ||
					strings.HasPrefix(imp, kitModule+"/devcmd") ||
					strings.HasPrefix(imp, kitModule+"/archtest") ||
					strings.HasPrefix(imp, kitModule+"/configx/configtest") {
					t.Errorf("%s（运行时生产包）禁止导入测试/开发依赖 %s", path, imp)
				}
			}
			if slices.Contains(nonTestingToolDirs, relDir) {
				if imp == "testing" ||
					strings.HasPrefix(imp, "testing/") ||
					strings.HasPrefix(imp, kitModule+"/database/dbtest") {
					t.Errorf("%s（非测试工具包）禁止导入 testing 或 dbtest：%s", path, imp)
				}
			}
			if slices.Contains(stdlibOnlyDirs, relDir) && strings.Contains(imp, ".") {
				t.Errorf("%s 仅允许依赖标准库，禁止导入 %s", path, imp)
			}
			if relDir == "server" {
				if strings.HasPrefix(imp, "github.com/jackc/pgx") ||
					strings.HasPrefix(imp, kitModule+"/database") ||
					strings.HasPrefix(imp, kitModule+"/configx") {
					t.Errorf("%s 禁止导入 %s", path, imp)
				}
			}
			if relDir == "database" {
				if strings.HasPrefix(imp, "github.com/go-chi/chi") ||
					strings.HasPrefix(imp, "github.com/spf13/viper") ||
					strings.HasPrefix(imp, kitModule+"/httpx") ||
					strings.HasPrefix(imp, kitModule+"/server") ||
					strings.HasPrefix(imp, kitModule+"/configx") {
					t.Errorf("%s 禁止导入 %s", path, imp)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk gokit: %v", err)
	}
}
