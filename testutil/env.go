package testutil

import (
	"bytes"
	"io"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/kzw200015/gokit/background"
)

// LockedBuffer 线程安全的内存日志缓冲，供并发测试安全捕获并读取日志输出。
type LockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *LockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *LockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Logger 返回输出到测试输出（仅失败或 -v 时显示）的文本格式 logger。
func Logger(t testing.TB) *slog.Logger {
	return SlogTo(t.Output())
}

// SlogTo 返回文本格式写入 w 的 logger。
func SlogTo(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, nil))
}

// StartBackground 依次调用 starters.Start 注册常驻任务并登记测试结束时的优雅停机，
// 等启动初始化收尾后返回（需在 testing/synctest 气泡内调用）。
// 返回的 stop 关闭后台管理器并等全部任务退出；测试结束时也会自动调用。
func StartBackground(t testing.TB, bg *background.Manager, starters ...interface{ Start() error }) (stop func()) {
	t.Helper()
	stop = bg.Shutdown
	t.Cleanup(stop)
	for _, s := range starters {
		if err := s.Start(); err != nil {
			t.Fatalf("start background service %T: %v", s, err)
		}
	}
	synctest.Wait()
	return stop
}
