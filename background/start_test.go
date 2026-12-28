package background_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/kzw200015/gokit/background"
)

func TestManagerGoAutoNumbersAndRespectsShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := background.NewManager()

		var ran atomic.Int32
		for range 3 {
			if err := m.Go("ephemeral", func(context.Context) {
				ran.Add(1)
			}); err != nil {
				t.Fatalf("Go: %v", err)
			}
		}
		m.Shutdown()
		if got := ran.Load(); got != 3 {
			t.Fatalf("ran = %d, want 3", got)
		}
		if err := m.Go("ephemeral", func(context.Context) {}); !errors.Is(err, background.ErrStopped) {
			t.Fatalf("Go after Shutdown = %v, want ErrStopped", err)
		}
	})
}

func TestStartSuccessAndRunsInBackground(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newManager(t)

		release := make(chan struct{})
		var ran atomic.Bool
		var taskCtxDone atomic.Bool

		got, err := background.Start(t.Context(), m, "sync", func(taskCtx context.Context) (int64, func(), error) {
			return 42, func() {
				ran.Store(true)
				<-release
				taskCtxDone.Store(taskCtx.Err() != nil)
			}, nil
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if got != 42 {
			t.Fatalf("Start val = %d, want 42", got)
		}

		// 同一前缀可连续启动多个并发任务（序号自动递增，不冲突）
		got2, err := background.Start(t.Context(), m, "sync", func(context.Context) (int64, func(), error) {
			return 43, nil, nil
		})
		if err != nil || got2 != 43 {
			t.Fatalf("second Start = (%d, %v), want (43, nil)", got2, err)
		}

		synctest.Wait()
		if !ran.Load() {
			t.Fatal("background run did not start")
		}
		close(release)
		synctest.Wait()
		m.Shutdown()
		if taskCtxDone.Load() {
			t.Fatal("taskCtx should not be canceled before release")
		}
	})
}

func TestStartCallerCanceledBeforeAndDuringPrepare(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newManager(t)

		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()

		var prepareCalled atomic.Bool
		_, err := background.Start(canceledCtx, m, "job", func(context.Context) (int, func(), error) {
			prepareCalled.Store(true)
			return 1, nil, nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pre-canceled Start = %v, want context.Canceled", err)
		}
		if prepareCalled.Load() {
			t.Fatal("prepare should not run when caller ctx is already canceled")
		}

		// 等待 prepare 期间调用方取消：Start 立即返回 ctx.Err()，且不阻塞后台协程完成收尾
		waitCtx, cancelWait := context.WithCancel(t.Context())
		prepareStarted := make(chan struct{})
		releasePrepare := make(chan struct{})
		var runFinished atomic.Bool

		resCh := make(chan error, 1)
		go func() {
			_, err := background.Start(waitCtx, m, "job", func(context.Context) (int, func(), error) {
				close(prepareStarted)
				<-releasePrepare
				return 99, func() {
					runFinished.Store(true)
				}, nil
			})
			resCh <- err
		}()

		<-prepareStarted
		cancelWait()
		if err := <-resCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight canceled Start = %v, want context.Canceled", err)
		}

		close(releasePrepare)
		m.Shutdown()
		if !runFinished.Load() {
			t.Fatal("background run should finish cleanly without blocking on ready channel")
		}
	})
}

func TestStartStoppedAndShutdownRaceDuringPrepare(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := background.NewManager()
		m.Shutdown()

		_, err := background.Start(t.Context(), m, "job", func(context.Context) (int, func(), error) {
			t.Fatal("prepare should not run after Shutdown")
			return 0, nil, nil
		})
		if !errors.Is(err, background.ErrStopped) {
			t.Fatalf("Start after Shutdown = %v, want ErrStopped", err)
		}

		// prepare 执行期间触发 Shutdown，taskCtx 被取消后返回的错误应包装 ErrStopped
		m2 := background.NewManager()
		prepareEntered := make(chan struct{})
		startDone := make(chan error, 1)
		go func() {
			_, err := background.Start(t.Context(), m2, "job", func(taskCtx context.Context) (int, func(), error) {
				close(prepareEntered)
				<-taskCtx.Done()
				return 0, nil, taskCtx.Err()
			})
			startDone <- err
		}()

		<-prepareEntered
		m2.Shutdown()

		err = <-startDone
		if !errors.Is(err, background.ErrStopped) {
			t.Fatalf("Start during Shutdown = %v, want wrapped ErrStopped", err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Start during Shutdown = %v, want wrapped context.Canceled", err)
		}
	})
}

func TestStartPrepareErrorPassthrough(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newManager(t)
		boom := errors.New("conflict")

		_, err := background.Start(t.Context(), m, "job", func(context.Context) (int, func(), error) {
			return 0, nil, boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("Start prepare error = %v, want %v", err, boom)
		}
		if errors.Is(err, background.ErrStopped) {
			t.Fatalf("ordinary prepare error should not wrap ErrStopped: %v", err)
		}
	})
}
