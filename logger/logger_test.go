package logger_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kzw200015/gokit/logger"
)

func TestConfigNormalizeAndValidate(t *testing.T) {
	t.Parallel()

	cfg := logger.Config{Level: " DEBUG ", Format: " TEXT "}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate valid config: %v", err)
	}
	if cfg.Level != "debug" || cfg.Format != "text" {
		t.Errorf("normalized = %+v", cfg)
	}

	if err := (logger.Config{Level: "trace", Format: "json"}).Validate(); err == nil {
		t.Error("invalid level should fail")
	}
	if err := (logger.Config{Level: "info", Format: "yaml"}).Validate(); err == nil {
		t.Error("invalid format should fail")
	}
	if err := (logger.BufferConfig{BufferSize: 0}).Validate(); err == nil {
		t.Error("zero buffer_size should fail")
	}
}

func TestNewWithBufferWriterAndContextIsolation(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	log, buf := logger.NewWithBufferWriter(&out, logger.Config{Level: "info", Format: "json"}, 10)
	ctx := logger.WithAttrs(t.Context(), slog.String("request_id", "req-1"))
	log.InfoContext(ctx, "hello", "k1", 1, "k2", 2, "k3", 3, "k4", 4, "k5", 5, "k6", 6)

	if !strings.Contains(out.String(), `"request_id":"req-1"`) {
		t.Errorf("stdout missing request_id: %s", out.String())
	}
	snap := buf.Snapshot()
	if len(snap.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(snap.Entries))
	}
	foundReqID := false
	for _, a := range snap.Entries[0].Attrs {
		if a.Key == "request_id" && a.Value == "req-1" {
			foundReqID = true
		}
	}
	if !foundReqID {
		t.Errorf("buffer missing request_id: %+v", snap.Entries[0].Attrs)
	}

	// 验证 bufferHandler.Handle 直接调用时也尊重级别过滤
	r := slog.NewRecord(time.Now(), slog.LevelDebug, "dropped", 0)
	if err := buf.Handler().Handle(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if got := len(buf.Snapshot().Entries); got != 1 {
		t.Errorf("debug record should be filtered, got %d entries", got)
	}
}
