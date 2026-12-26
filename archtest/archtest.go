// Package archtest 通过 AST 扫描守护按领域三层（handler → service → dao）划分的包依赖边界，
// 新增或删除业务领域无需手工维护规则，并支持注入项目专属的外部适配器与附加规则。
package archtest

import (
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// DefaultKitModule 默认基础设施库模块路径。
const DefaultKitModule = "github.com/kzw200015/gokit"

// ImportContext 描述一次待检查的包导入上下文，供自定义规则回调使用。
type ImportContext struct {
	FilePath       string
	RelDir         string
	IsTest         bool
	ImportPath     string
	InternalPrefix string
	KitModule      string
}

// Options 配置架构边界检查路径与项目扩展规则；零值字段使用常规布局默认值（假设测试位于 internal/ 下）。
type Options struct {
	// KitModule 基础设施库模块路径，留空默认 DefaultKitModule。
	KitModule string
	// RootDir 待扫描的 internal 根目录，留空默认 "."。
	RootDir string
	// GoModPath 项目 go.mod 路径，用于解析 module path，留空默认 "../go.mod"。
	GoModPath string
	// MigrationsDir 数据库迁移目录，留空默认 "../db/migrations"（默认路径不存在时跳过）；
	// 显式指定但目录不存在时 fail-fast 报错；设为 "-" 时跳过迁移扫描。
	MigrationsDir string
	// PlatformDirs 除默认平台/测试目录（app、testenv、apitest、infra）外，
	// 额外豁免“纯计算包”约束的 internal 一级目录名（例如项目自建的 config、locks、testdb）。
	PlatformDirs []string
	// ForbidLocalInfra 为 true 时禁止项目在 internal/infra 下自建基础设施包（即使文件无 import 也会报错），防止与基础库产生漂移。
	ForbidLocalInfra bool
	// ExternalAdapter 判断 internal 下的相对导入路径是否属于外部适配器子包（如 catalog/jellyfin、source/<adapter>），
	// 返回适配器根路径（如 "source/bilibili"）与 true；外部适配器只允许 internal/app 与自身引用。
	ExternalAdapter func(relImport string) (adapterRoot string, ok bool)
	// ExtraRule 项目专属的附加导入规则（同时覆盖生产与测试文件）；返回非空字符串表示违规原因。
	ExtraRule func(ctx ImportContext) string
	// ExtraMigrationRule 数据库迁移目录的附加规则；返回非空字符串表示违规原因。
	ExtraMigrationRule func(ctx ImportContext) string
}

var defaultPlatformDirs = []string{"app", "testenv", "apitest", "infra"}

func (o Options) resolve() (resolved Options, explicitMigrations bool) {
	resolved = o
	if resolved.KitModule == "" {
		resolved.KitModule = DefaultKitModule
	}
	if resolved.RootDir == "" {
		resolved.RootDir = "."
	}
	if resolved.GoModPath == "" {
		resolved.GoModPath = filepath.Join("..", "go.mod")
	}
	if resolved.MigrationsDir == "" {
		resolved.MigrationsDir = filepath.Join("..", "db", "migrations")
	} else {
		explicitMigrations = true
	}
	return resolved, explicitMigrations
}

// Check 扫描 RootDir 与 MigrationsDir 下的全部 Go 文件，对违规导入调用 t.Errorf。
func Check(t *testing.T, opts Options) {
	t.Helper()
	opts, explicitMigrations := opts.resolve()

	modPath := readModulePath(t, opts.GoModPath)
	internalPrefix := modPath + "/internal/"

	c := checker{
		opts:           opts,
		internalPrefix: internalPrefix,
		platformDirs:   slices.Concat(defaultPlatformDirs, opts.PlatformDirs),
	}

	fset := token.NewFileSet()
	walkGoFiles(t, fset, opts.RootDir, func(path, relDir string, isTest bool, imports []string) {
		if relDir == "." && isTest {
			return
		}
		if opts.ForbidLocalInfra && hasPathPrefix(relDir, "infra") {
			t.Errorf("%s 禁止在 internal/infra 下自建基础设施包：若基础库 %s 存在缺陷或能力缺失，请直接指出并在基础库中修复，禁止在业务仓绕行打补丁", path, opts.KitModule)
			return
		}
		for _, imp := range imports {
			if reason := c.violationReason(path, relDir, isTest, imp); reason != "" {
				t.Errorf("%s 禁止导入 %s：%s", path, imp, reason)
			}
		}
	})

	if opts.MigrationsDir != "-" {
		_, err := os.Stat(opts.MigrationsDir)
		switch {
		case err == nil:
			walkGoFiles(t, fset, opts.MigrationsDir, func(path, relDir string, isTest bool, imports []string) {
				if isTest {
					return
				}
				for _, imp := range imports {
					if reason := c.migrationViolationReason(path, relDir, imp); reason != "" {
						t.Errorf("%s 禁止导入 %s：%s", path, imp, reason)
					}
				}
			})
		case !explicitMigrations && errors.Is(err, os.ErrNotExist):
			// 默认迁移目录不存在时跳过
		default:
			t.Fatalf("archtest: stat migrations dir %s: %v", opts.MigrationsDir, err)
		}
	}
}

type checker struct {
	opts           Options
	internalPrefix string
	platformDirs   []string
}

func (c checker) violationReason(path, relDir string, isTest bool, imp string) string {
	ctx := ImportContext{
		FilePath:       path,
		RelDir:         relDir,
		IsTest:         isTest,
		ImportPath:     imp,
		InternalPrefix: c.internalPrefix,
		KitModule:      c.opts.KitModule,
	}

	if c.opts.ExtraRule != nil {
		if reason := c.opts.ExtraRule(ctx); reason != "" {
			return reason
		}
	}

	if hasPathPrefix(relDir, "infra") {
		if strings.HasPrefix(imp, c.internalPrefix) && !hasPathPrefix(imp, c.internalPrefix+"infra") {
			return "基础设施（infra）不依赖业务包"
		}
		return ""
	}

	// 以下分层与适配器隔离规则只约束生产代码，测试代码允许按需组装。
	if isTest {
		return ""
	}

	if impAdapter, ok := c.externalAdapterImport(imp); ok &&
		!hasPathPrefix(relDir, "app") && !hasPathPrefix(relDir, impAdapter) {
		return "外部适配器只由 internal/app 装配，业务代码依赖领域根包接口"
	}

	impDomain, impLayer, impIsDomain := c.domainLayer(imp)
	curDomain, curLayer, curIsDomain := c.splitDomainLayer(relDir)

	if impIsDomain && impLayer == "dao" {
		if !curIsDomain || curDomain != impDomain || (curLayer != "service" && curLayer != "dao") {
			return "领域 dao 只允许本领域 service 引用；跨领域只调用对方 service 或在自己 dao 中写查询"
		}
	}

	if impIsDomain && impLayer == "service" {
		allowed := hasPathPrefix(relDir, "app") ||
			hasPathPrefix(relDir, "testenv") ||
			(curIsDomain && curLayer == "handler" && curDomain == impDomain) ||
			(curIsDomain && curLayer == "service")
		if !allowed {
			return "handler 只调用本领域的 service；领域之间只有 service 调用对方的 service"
		}
	}

	if !curIsDomain {
		if c.isPlatformOrTestDir(relDir) {
			return ""
		}
		if c.isDatabaseImport(imp) {
			return "纯计算包与外部适配器不访问数据库"
		}
		if c.isHTTPImport(imp) {
			return "纯计算包与外部适配器不依赖 HTTP 层或 apierr"
		}
		if impIsDomain {
			return "纯计算包与外部适配器不反向依赖业务领域三层（handler/service/dao）"
		}
		return ""
	}

	switch curLayer {
	case "handler":
		if c.isDatabaseImport(imp) {
			return "handler 经 service 访问数据库"
		}
		if hasPathPrefix(imp, "github.com/go-chi/chi") {
			return "路由统一在 internal/app 集中注册，领域 handler 不直接依赖路由库"
		}
	case "service":
		if imp == "net/http" ||
			hasPathPrefix(imp, "github.com/go-chi/chi") ||
			c.isHTTPTransportImport(imp) ||
			(impIsDomain && impLayer == "handler") {
			return "service 不依赖 HTTP 层"
		}
	case "dao":
		if imp == "net/http" ||
			c.isHTTPImport(imp) ||
			(impIsDomain && impLayer == "handler") {
			return "dao 不依赖 HTTP 层或 handler"
		}
	}
	return ""
}

func (c checker) migrationViolationReason(path, relDir, imp string) string {
	if c.opts.ExtraMigrationRule != nil {
		if reason := c.opts.ExtraMigrationRule(ImportContext{
			FilePath:       path,
			RelDir:         relDir,
			ImportPath:     imp,
			InternalPrefix: c.internalPrefix,
			KitModule:      c.opts.KitModule,
		}); reason != "" {
			return reason
		}
	}
	rel, ok := strings.CutPrefix(imp, c.internalPrefix)
	if !ok || hasPathPrefix(rel, "infra") {
		return ""
	}
	if c.isPlatformOrTestDir(rel) {
		return "数据库迁移不依赖应用装配或测试包"
	}
	if _, ok := c.externalAdapterImport(imp); ok {
		return "数据库迁移不依赖外部适配器"
	}
	if _, _, isDomain := c.splitDomainLayer(rel); isDomain {
		return "数据库迁移不依赖业务领域三层（handler/service/dao）"
	}
	return ""
}

func (c checker) isDatabaseImport(imp string) bool {
	return hasPathPrefix(imp, "github.com/jackc/pgx") ||
		hasPathPrefix(imp, c.opts.KitModule+"/database")
}

func (c checker) isHTTPImport(imp string) bool {
	return hasPathPrefix(imp, "github.com/go-chi/chi") ||
		hasPathPrefix(imp, c.opts.KitModule+"/httpx") ||
		hasPathPrefix(imp, c.opts.KitModule+"/server")
}

func (c checker) isHTTPTransportImport(imp string) bool {
	return hasPathPrefix(imp, c.opts.KitModule+"/httpx/request") ||
		hasPathPrefix(imp, c.opts.KitModule+"/httpx/response") ||
		hasPathPrefix(imp, c.opts.KitModule+"/server")
}

func (c checker) isPlatformOrTestDir(relDir string) bool {
	top, _, _ := strings.Cut(relDir, "/")
	return slices.Contains(c.platformDirs, top)
}

func (c checker) externalAdapterImport(imp string) (string, bool) {
	if c.opts.ExternalAdapter == nil {
		return "", false
	}
	rel, ok := strings.CutPrefix(imp, c.internalPrefix)
	if !ok || rel == "" {
		return "", false
	}
	return c.opts.ExternalAdapter(rel)
}

func (c checker) domainLayer(imp string) (domain, layer string, ok bool) {
	rel, found := strings.CutPrefix(imp, c.internalPrefix)
	if !found {
		return "", "", false
	}
	return c.splitDomainLayer(rel)
}

func (c checker) splitDomainLayer(rel string) (domain, layer string, ok bool) {
	parts := strings.Split(rel, "/")
	if len(parts) < 2 || c.isPlatformOrTestDir(rel) {
		return "", "", false
	}
	switch last := parts[len(parts)-1]; last {
	case "handler", "service", "dao":
		return strings.Join(parts[:len(parts)-1], "/"), last, true
	default:
		return "", "", false
	}
}

func hasPathPrefix(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func walkGoFiles(t *testing.T, fset *token.FileSet, root string, visit func(path, relDir string, isTest bool, imports []string)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relDir := filepath.ToSlash(filepath.Dir(rel))
		isTest := strings.HasSuffix(path, "_test.go")

		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		imports := make([]string, 0, len(file.Imports))
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			imports = append(imports, imp)
		}
		visit(path, relDir, isTest, imports)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

func readModulePath(t *testing.T, goModPath string) string {
	t.Helper()
	data, err := os.ReadFile(goModPath)
	if err != nil {
		t.Fatalf("read %s: %v", goModPath, err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			mod := fields[1]
			if unquoted, err := strconv.Unquote(mod); err == nil {
				return unquoted
			}
			return mod
		}
	}
	t.Fatalf("module directive not found in %s", goModPath)
	return ""
}
