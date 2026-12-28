package local

import (
	"sync"
)

// ---------- keyLocks ----------

// keyLocks 按 key 粒度的读写锁映射表。
//
// 锁对象采用引用计数回收：没有人持有时从表中摘除，避免长期运行下按对象数量
// 无限增长（对象可达百万级，只增不减的 map 是稳定的内存泄漏）。
type keyLocks struct {
	mu sync.Mutex          // 保护 m 的互斥锁
	m  map[string]*keyLock // key -> 读写锁映射
}

type keyLock struct {
	mu   sync.RWMutex // 该 key 的读写锁
	refs int          // 持锁者数量（含等待者），归零后从表中摘除
}

func newKeyLocks() *keyLocks { return &keyLocks{m: map[string]*keyLock{}} }

// acquire 取出 key 的锁并增加引用计数；返回的锁必须交回 release。
func (k *keyLocks) acquire(key string) *keyLock {
	k.mu.Lock()
	defer k.mu.Unlock()
	l, ok := k.m[key]
	if !ok {
		l = &keyLock{}
		k.m[key] = l
	}
	l.refs++
	return l
}

// release 解锁（unlock 为对应的 Unlock/RUnlock）并递减引用计数；归零时摘除表项。
// 先解锁再操作计数：k.mu 与 l.mu 从不被同时持有，不会形成锁序环。
func (k *keyLocks) release(key string, l *keyLock, unlock func()) {
	unlock()
	k.mu.Lock()
	l.refs--
	if l.refs <= 0 {
		delete(k.m, key)
	}
	k.mu.Unlock()
}

// Lock 获取写锁，返回解锁函数：defer d.keys.Lock(key)()
func (k *keyLocks) Lock(key string) func() {
	l := k.acquire(key)
	l.mu.Lock()
	return func() { k.release(key, l, l.mu.Unlock) }
}

// RLock 获取读锁，返回解锁函数：defer d.keys.RLock(key)()
func (k *keyLocks) RLock(key string) func() {
	l := k.acquire(key)
	l.mu.RLock()
	return func() { k.release(key, l, l.mu.RUnlock) }
}

// size 当前表内锁对象数量，仅测试使用。
func (k *keyLocks) size() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.m)
}
