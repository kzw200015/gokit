// Package configtest 提供配置模板（config.example.yaml）与代码默认值同步的测试断言。
// 独立于 configx 包，避免生产二进制引入 testing 包及其命令行标志。
package configtest

import (
	"os"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kzw200015/gokit/configx"
)

// AssertExampleSync 验证 examplePath（如 configs/config.example.yaml）列全了 defaults 的全部配置项，
// 且加载后的结果与 defaults（经 adjustWant 补齐必填项后）完全一致。
// envOverrides 的键不带 EnvPrefix 前缀（例如 "DATABASE_DSN"），用于为模板中留空的必填项提供校验值；
// cmpOpts 可选，透传给结构体值比较的 cmp.Diff（例如含未导出字段的自定义类型比较器）。
func AssertExampleSync[T any](
	t *testing.T,
	examplePath string,
	defaults T,
	opts configx.Options,
	envOverrides map[string]string,
	adjustWant func(*T),
	cmpOpts ...cmp.Option,
) {
	t.Helper()

	for k, v := range envOverrides {
		if opts.EnvPrefix != "" {
			t.Setenv(opts.EnvPrefix+"_"+k, v)
		} else {
			t.Setenv(k, v)
		}
	}

	got, err := configx.Load(examplePath, defaults, opts)
	if err != nil {
		t.Fatalf("load example config %s: %v", examplePath, err)
	}
	want := defaults
	if adjustWant != nil {
		adjustWant(&want)
	}
	if diff := cmp.Diff(want, *got, cmpOpts...); diff != "" {
		t.Errorf("example config values differ from defaults (-defaults +example):\n%s", diff)
	}

	raw, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatalf("read example config %s: %v", examplePath, err)
	}
	fileKeys, err := configx.YAMLKeys(raw)
	if err != nil {
		t.Fatalf("parse example config %s: %v", examplePath, err)
	}
	if diff := cmp.Diff(configx.AllKeys(defaults), fileKeys, cmpopts.SortSlices(strings.Compare)); diff != "" {
		t.Errorf("example config keys differ from defaults (-defaults +example):\n%s", diff)
	}
}
