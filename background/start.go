package background

import (
	"context"
	"errors"
	"fmt"
)

// Start 在管理器 m 上启动一个两阶段后台任务：先在任务协程内同步执行 prepare(taskCtx)，
// 将结果或错误回传给调用方，prepare 成功后继续在后台执行其返回的 run（可为 nil）。
//
// 任务 ID 由 idPrefix 加管理器内递增序号自动生成（经 Manager.Go），适用于无需按固定 ID 调用 Remove 的触发型后台任务；
// 需要固定 ID 与 Remove 控制的常驻任务仍应使用 Manager.Add。
//
// 错误与取消语义：
//   - 调用方 ctx 在启动前或等待 prepare 期间已取消时，返回 ctx.Err()（已通过 prepare 的后台工作不受影响）；
//   - 管理器已关闭，或在 prepare 失败时 taskCtx 已因停机被取消，返回包装了 ErrStopped 的错误；
//   - prepare 返回的其他错误原样返回给调用方。
func Start[T any](
	ctx context.Context,
	m *Manager,
	idPrefix string,
	prepare func(taskCtx context.Context) (val T, run func(), err error),
) (T, error) {
	var zero T
	if m == nil {
		panic("background: nil manager")
	}
	if idPrefix == "" {
		panic("background: empty task id prefix")
	}
	if prepare == nil {
		panic("background: nil prepare func")
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}

	type startResult struct {
		val T
		err error
	}
	ready := make(chan startResult, 1)
	err := m.Go(idPrefix, func(taskCtx context.Context) {
		val, run, err := prepare(taskCtx)
		if err != nil {
			if taskCtx.Err() != nil && !errors.Is(err, ErrStopped) {
				ready <- startResult{err: fmt.Errorf("%w: %w", ErrStopped, err)}
				return
			}
			ready <- startResult{err: err}
			return
		}
		ready <- startResult{val: val}
		if run != nil {
			run()
		}
	})
	if err != nil {
		return zero, err
	}

	select {
	case res := <-ready:
		return res.val, res.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
