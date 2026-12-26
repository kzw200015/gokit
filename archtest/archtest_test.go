package archtest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckerRules(t *testing.T) {
	t.Parallel()

	c := checker{
		opts: Options{
			KitModule:    DefaultKitModule,
			PlatformDirs: []string{"config", "locks", "testdb"},
			ExternalAdapter: func(rel string) (string, bool) {
				if sub, ok := strings.CutPrefix(rel, "source/"); ok && sub != "" {
					adapter, _, _ := strings.Cut(sub, "/")
					if adapter != "handler" {
						return "source/" + adapter, true
					}
				}
				return "", false
			},
			ExtraRule: func(ctx ImportContext) string {
				if hasPathPrefix(ctx.RelDir, "dandan") && hasPathPrefix(ctx.ImportPath, ctx.KitModule+"/httpx/apierr") {
					return "dandan must not import apierr"
				}
				return ""
			},
		},
		internalPrefix: "example.com/app/internal/",
		platformDirs:   slices.Concat(defaultPlatformDirs, []string{"config", "locks", "testdb"}),
	}

	for _, tt := range []struct {
		name    string
		relDir  string
		isTest  bool
		imp     string
		wantHit bool
	}{
		{"allowed handler -> own service", "item/handler", false, "example.com/app/internal/item/service", false},
		{"allowed service -> own dao", "item/service", false, "example.com/app/internal/item/dao", false},
		{"allowed service -> other service", "order/service", false, "example.com/app/internal/item/service", false},
		{"allowed service -> gokit apierr", "item/service", false, DefaultKitModule + "/httpx/apierr", false},
		{"allowed app -> external adapter", "app", false, "example.com/app/internal/source/bilibili", false},
		{"allowed locks -> gokit database", "locks", false, DefaultKitModule + "/database", false},
		{"forbid handler -> other service", "order/handler", false, "example.com/app/internal/item/service", true},
		{"forbid handler -> gokit database", "item/handler", false, DefaultKitModule + "/database", true},
		{"forbid handler -> chi", "item/handler", false, "github.com/go-chi/chi/v5", true},
		{"forbid service -> gokit request", "item/service", false, DefaultKitModule + "/httpx/request", true},
		{"forbid service -> gokit server", "item/service", false, DefaultKitModule + "/server", true},
		{"forbid service -> other dao", "order/service", false, "example.com/app/internal/item/dao", true},
		{"forbid service -> external adapter", "item/service", false, "example.com/app/internal/source/bilibili", true},
		{"forbid dao -> net/http", "item/dao", false, "net/http", true},
		{"forbid dao -> gokit httpx", "item/dao", false, DefaultKitModule + "/httpx/response", true},
		{"forbid dao -> handler", "item/dao", false, "example.com/app/internal/item/handler", true},
		{"forbid pure pkg -> gokit database", "naming", false, DefaultKitModule + "/database", true},
		{"forbid pure pkg -> gokit apierr", "naming", false, DefaultKitModule + "/httpx/apierr", true},
		{"extra rule applies to test", "dandan/handler", true, DefaultKitModule + "/httpx/apierr", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := c.violationReason("x.go", tt.relDir, tt.isTest, tt.imp)
			if (got != "") != tt.wantHit {
				t.Errorf("violationReason = %q, wantHit = %v", got, tt.wantHit)
			}
		})
	}
}

func TestReadModulePathAndCheckEndToEnd(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	goMod := filepath.Join(dir, "go.mod")
	if err := os.WriteFile(goMod, []byte("module\t\"example.com/my-app\" // inline comment\n\ngo 1.27.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readModulePath(t, goMod); got != "example.com/my-app" {
		t.Fatalf("readModulePath = %q, want example.com/my-app", got)
	}

	internalDir := filepath.Join(dir, "internal")
	migrationsDir := filepath.Join(dir, "db", "migrations")
	for rel, content := range map[string]string{
		"internal/item/dao/dao.go":         "package dao\n",
		"internal/item/service/service.go": "package service\nimport _ \"example.com/my-app/internal/item/dao\"\n",
		"internal/item/handler/handler.go": "package handler\nimport _ \"example.com/my-app/internal/item/service\"\n",
		"internal/app/app.go":              "package app\nimport _ \"example.com/my-app/internal/item/handler\"\n",
		"db/migrations/00001_init.go":      "package migrations\nimport _ \"fmt\"\n",
	} {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	Check(t, Options{
		RootDir:          internalDir,
		GoModPath:        goMod,
		MigrationsDir:    migrationsDir,
		ForbidLocalInfra: true,
	})
}
