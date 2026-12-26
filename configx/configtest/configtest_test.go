package configtest_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kzw200015/gokit/configx"
	"github.com/kzw200015/gokit/configx/configtest"
)

type opaqueValue struct {
	raw string
}

type sampleConfig struct {
	Name   string      `mapstructure:"name"`
	Parsed opaqueValue `mapstructure:"-"`
}

func (c *sampleConfig) Validate() error {
	c.Parsed = opaqueValue{raw: "parsed:" + c.Name}
	return nil
}

func TestAssertExampleSyncWithCmpOption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.example.yaml")
	if err := os.WriteFile(path, []byte("name: \"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	equalOpaque := cmp.Comparer(func(a, b opaqueValue) bool { return a.raw == b.raw })
	configtest.AssertExampleSync(
		t,
		path,
		sampleConfig{},
		configx.Options{EnvPrefix: "TEST"},
		map[string]string{"NAME": "hello"},
		func(want *sampleConfig) {
			want.Name = "hello"
			want.Parsed = opaqueValue{raw: "parsed:hello"}
		},
		equalOpaque,
	)
}
