package database

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"slices"

	"github.com/jackc/pgx/v5"
)

// 业务短写事务使用的事务级咨询锁（pg_advisory_xact_lock / pg_advisory_xact_lock_shared）：
// 锁随当前事务提交或回滚自动释放，不跨事务占用连接，兼容 PgBouncer transaction pooling。
// 与跨网络 IO 的长时任务互斥（leases 表租约，见 lease.go）正交。
//
// 采用 PostgreSQL 原生双 int4 重载（classid, objid）：
//   - classid 为 LockNamespace（int32）：跨命名空间绝对零碰撞，且在 pg_locks 中直接可读；
//   - objid 为动态锁键映射的 int32：
//     * 无身份 ID（全局锁）映射为 0；
//     * 单正整数 ID（1..MaxInt32）无损保留原值；
//     * 其余（<= 0、> MaxInt32、多字段或命名字符串键）经 SHA-256 映射到非 0 int32，避免与全局锁 0 碰撞。
//
// 业务项目应在自身包内集中登记 LockNamespace 常量并约定全局固定加锁偏序。

// LockNamespace 标识一类业务协调边界，直接作为 PostgreSQL advisory lock 的 classid（必须为正整数）。
// 调整已发布命名空间的取值会导致新旧版本实例间不再互斥，变更时须停机切换。
type LockNamespace int32

// LockKey 表示事务级咨询锁的目标身份：命名空间 + 整数身份列表或动态字符串键。
// 通过 NewLockKey 或 NewNamedLockKey 构造。
type LockKey struct {
	namespace LockNamespace
	ids       []int64
	name      string
	named     bool
}

// NewLockKey 用命名空间与任意数量 int64 身份构造锁键（0 个表示命名空间级全局锁，1 个常规正自增 ID 原样落入 pg_locks.objid）。
func NewLockKey(namespace LockNamespace, ids ...int64) LockKey {
	return LockKey{
		namespace: namespace,
		ids:       slices.Clone(ids),
	}
}

// NewNamedLockKey 用命名空间与非空动态字符串键构造锁键（例如外部单号、路径或组合标识）。
func NewNamedLockKey(namespace LockNamespace, name string) LockKey {
	return LockKey{
		namespace: namespace,
		name:      name,
		named:     true,
	}
}

// LockMode 必须在入口确定，不先取共享锁再升级排他锁。
type LockMode bool

const (
	LockShared    LockMode = false
	LockExclusive LockMode = true
)

type pgLockTarget struct {
	classID int32
	objID   int32
	key     LockKey
}

// AdvisoryLock 在当前事务连接上按两段式 (classid, objid) 取事务级咨询锁，提交或回滚时自动释放。
// 同一键的共享锁可并存，排他锁与共享、排他锁均互斥；仅协调遵循同一协议的入口。
// 传入多个键时，内部先映射为底层 (classid, objid) 按确定性顺序排序并去重后经 pgx.Batch 一次往返取锁，不修改调用方切片；
// 批次内排序不能修正跨调用的逆序取锁，完整锁序仍由业务事务入口负责。
func AdvisoryLock(ctx context.Context, tx pgx.Tx, mode LockMode, keys ...LockKey) error {
	if len(keys) == 0 {
		return nil
	}
	for _, key := range keys {
		if key.namespace <= 0 {
			return fmt.Errorf("lock namespace %d must be positive", key.namespace)
		}
		if key.named && key.name == "" {
			return fmt.Errorf("named lock key in namespace %d must not be empty", key.namespace)
		}
	}

	sql := `SELECT pg_advisory_xact_lock_shared($1::int, $2::int)`
	if mode == LockExclusive {
		sql = `SELECT pg_advisory_xact_lock($1::int, $2::int)`
	}

	if len(keys) == 1 {
		key := keys[0]
		if _, err := tx.Exec(ctx, sql, int32(key.namespace), key.objID()); err != nil {
			return fmt.Errorf("acquire transaction lock %s: %w", key, err)
		}
		return nil
	}

	targets := make([]pgLockTarget, len(keys))
	for i, key := range keys {
		targets[i] = pgLockTarget{
			classID: int32(key.namespace),
			objID:   key.objID(),
			key:     key,
		}
	}
	slices.SortFunc(targets, func(a, b pgLockTarget) int {
		if c := cmp.Compare(a.classID, b.classID); c != 0 {
			return c
		}
		return cmp.Compare(a.objID, b.objID)
	})
	targets = slices.CompactFunc(targets, func(a, b pgLockTarget) bool {
		return a.classID == b.classID && a.objID == b.objID
	})

	batch := &pgx.Batch{}
	for _, target := range targets {
		batch.Queue(sql, target.classID, target.objID)
	}
	results := tx.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()
	for _, target := range targets {
		if _, err := results.Exec(); err != nil {
			return fmt.Errorf("acquire transaction lock %s: %w", target.key, err)
		}
	}
	if err := results.Close(); err != nil {
		return fmt.Errorf("finish transaction locks: %w", err)
	}
	return nil
}

func (k LockKey) objID() int32 {
	if !k.named {
		switch len(k.ids) {
		case 0:
			return 0
		case 1:
			// 常规正自增 ID（[1, MaxInt32]）严格 1:1 零碰撞且在 pg_locks.objid 直接可读；
			// 0、负数及超大 ID 走 SHA-256，避免与全局锁 0 或正整数发生确定性碰撞。
			if k.ids[0] >= 1 && k.ids[0] <= math.MaxInt32 {
				return int32(k.ids[0])
			}
		}
	}

	h := sha256.New()
	if k.named {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(len(k.ids)))
	h.Write(buf[:])
	for _, id := range k.ids {
		binary.BigEndian.PutUint64(buf[:], uint64(id))
		h.Write(buf[:])
	}
	binary.BigEndian.PutUint64(buf[:], uint64(len(k.name)))
	h.Write(buf[:])
	h.Write([]byte(k.name))

	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	obj := int32(binary.BigEndian.Uint32(sum[:4]))
	if obj == 0 {
		// 避开保留给命名空间全局锁的 0。
		return -1
	}
	return obj
}

func (k LockKey) String() string {
	if k.named {
		return fmt.Sprintf("ns=%d name=%q", k.namespace, k.name)
	}
	return fmt.Sprintf("ns=%d ids=%v", k.namespace, k.ids)
}
