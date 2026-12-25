// Package lifecycle 提供应用生命周期管理与优雅退出能力。
//
// 基于标准库实现，零第三方依赖（仅使用同仓 glog 记录日志），支持：
//   - 监听系统信号（SIGTERM/SIGINT）触发退出
//   - 代码主动触发退出与 actor 出错即关
//   - 通过统一 context 广播退出信号
//   - 按阶段顺序释放外部资源
//   - 退出时等待 actor 收尾完成，超时兜底防止卡死
package lifecycle

import (
	"context"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/morehao/golib/glog"
)

const (
	// order 常量用于 AddCloser/AddCloseFunc 的 stage 参数，
	// 数值越大越晚执行。HTTP 服务最先关闭，日志最后 flush。

	// OrderServer HTTP 服务，最先关闭以停止接收新流量
	OrderServer = 100
	// OrderApp 应用层业务资源
	OrderApp = 200
	// OrderStorage DB / Redis / 分布式锁等依赖资源
	OrderStorage = 300
	// OrderLog 日志 flush，最后执行
	OrderLog = 400
)

// 默认超时时间
const (
	defaultExitTimeout = 15 * time.Second
	defaultHTTPTimeout = 10 * time.Second
)

var (
	defaultLCMu sync.Mutex
	defaultLC   *LifeCycle
)

// Default 返回全局默认生命周期实例。
// 该实例为懒加载单例，可在任意程序入口直接调用。
func Default() *LifeCycle {
	defaultLCMu.Lock()
	defer defaultLCMu.Unlock()
	if defaultLC == nil {
		defaultLC = New()
	}
	return defaultLC
}

// SetInstance 覆盖全局默认实例，主要用于测试时注入替代实现。
// 传入 nil 会恢复为默认懒加载行为。
// 与 Default() 并发安全，但一般仅应在单线程的初始化 / 测试阶段调用。
func SetInstance(lc *LifeCycle) {
	defaultLCMu.Lock()
	defer defaultLCMu.Unlock()
	defaultLC = lc
}

// LifeCycle 应用生命周期。
type LifeCycle struct {
	ctx         context.Context
	cancel      context.CancelFunc
	childCtx    context.Context    // 对外暴露的派生 context，外部无法取消
	childCancel context.CancelFunc // 保留引用，随父 ctx 取消自动级联释放
	chExit      chan struct{}

	mu      sync.Mutex
	started bool
	// shuttingDown 表示退出编排已开始：此后再登记的 HTTP waiter 不再等待，
	// 避免与 httpWG.Wait 产生 Add/Wait 竞态（此时 Done() 已关闭，server 会自行 Shutdown）。
	shuttingDown bool
	// httpWG 跟踪正在运行的 RunHTTPServer（goroutine 用法）：退出编排会等它们
	// Shutdown 完成后再继续收尾，效果等价于 actor 的 waitActors。
	httpWG sync.WaitGroup

	exitTimeout time.Duration
	httpTimeout time.Duration
	listenSigs  []os.Signal

	closers *closerSet
	actors  []*actor
}

// New 创建一个生命周期实例。
func New() *LifeCycle {
	ctx, cancel := context.WithCancel(context.Background())
	childCtx, childCancel := context.WithCancel(ctx)
	return &LifeCycle{
		ctx:         ctx,
		cancel:      cancel,
		childCtx:    childCtx,
		childCancel: childCancel,
		chExit:      make(chan struct{}),
		exitTimeout: defaultExitTimeout,
		httpTimeout: defaultHTTPTimeout,
		listenSigs:  []os.Signal{syscall.SIGTERM, os.Interrupt},
		closers:     newCloserSet(),
	}
}

// SetSignals 设置监听的系统信号，默认 SIGTERM 与 SIGINT(Interrupt)。
func (l *LifeCycle) SetSignals(sigs ...os.Signal) {
	if len(sigs) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.listenSigs = append([]os.Signal(nil), sigs...)
}

// SetTimeout 设置退出总超时时间，超过后强制退出。
func (l *LifeCycle) SetTimeout(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.exitTimeout = d
}

// Timeout 返回退出总超时时间。
func (l *LifeCycle) Timeout() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.exitTimeout
}

// SetHTTPTimeout 设置 HTTP 优雅关闭等待在途请求的宽限时间。
func (l *LifeCycle) SetHTTPTimeout(d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.httpTimeout = d
}

// HTTPTimeout 返回 HTTP 优雅关闭宽限时间。
func (l *LifeCycle) HTTPTimeout() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.httpTimeout
}

// Context 返回广播退出信号的 context，后台任务 / 消费者应监听其 Done()。
// 返回的是内部 context 的派生副本：外部调用方无法取消它，只能监听退出信号。
// 任何退出触发源（信号、Exit()、actor 出错）都会取消它。
func (l *LifeCycle) Context() context.Context {
	return l.childCtx
}

// Done 返回退出通知 channel，触发退出后关闭。
// 与 Context() 是同一份退出广播的两个视图：任何退出触发源（信号、Exit()、
// actor 出错）都会关闭它，只监听 Done() 的消费者与监听 Context().Done() 的
// 消费者在同一时刻被唤醒。
func (l *LifeCycle) Done() <-chan struct{} {
	return l.chExit
}

// AddCloser 注册按 stage 阶段排序执行的关闭动作，stage 越大越晚执行。
func (l *LifeCycle) AddCloser(stage int, c io.Closer) {
	if c == nil {
		return
	}
	l.closers.add(stage, c)
}

// AddCloseFunc 注册按 stage 阶段排序执行的关闭函数。
func (l *LifeCycle) AddCloseFunc(stage int, f func() error) {
	if f == nil {
		return
	}
	l.AddCloser(stage, closerFunc(f))
}

// AddActor 注册一个 actor。
//
// run 返回非 nil error 或 panic 时会触发整体退出（出错即关）；
// run 内部应监听 l.Context().Done() 以在退出时正常返回。
// cancel 可选，退出编排时并发调用。
// 生命周期启动（Wait）之后注册会被忽略并记录警告。
func (l *LifeCycle) AddActor(name string, run func(ctx context.Context) error, cancel func()) {
	if run == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started {
		glog.Warnf(l.ctx, "lifecycle: add actor %q ignored: lifecycle already started", name)
		return
	}
	l.actors = append(l.actors, &actor{name: name, run: run, cancel: cancel, done: make(chan struct{})})
}

// Exit 主动触发退出。重复调用安全。
// 触发后立即关闭 Done() 并取消 Context()，后台任务 / 消费者可据此协作停止。
func (l *LifeCycle) Exit() {
	l.broadcastExit()
}

// broadcastExit 广播退出：关闭 Done() 并取消 Context()，两者是同一份广播的两个视图。
// Exit() 与退出编排（信号 / actor 出错触发的 shutdown）都走这里，保证任何
// 触发源下只监听 Done() 的消费者也能被唤醒。重复调用安全。
func (l *LifeCycle) broadcastExit() {
	closeCh(l.chExit)
	l.cancel()
}

// Wait 阻塞直至退出（收到信号、Exit() 或 actor 出错），随后执行收尾并退出进程。
//
// 正常情况下以 os.Exit(0) 结束；若超时未完成收尾则以 os.Exit(1) 强制退出。
// 重复调用无效（仅首次生效）。
func (l *LifeCycle) Wait() {
	if !l.startActors() {
		return
	}
	l.waitTrigger()
}

// startActors 启动所有 actor 的 run，并监听错误。
// 任一个 actor 返回 error 即触发整体退出。
// 返回 false 表示生命周期已启动（重复调用），调用方应直接返回。
func (l *LifeCycle) startActors() bool {
	// 快照 actors，避免并发注册被正在执行的退出编排感知
	l.mu.Lock()
	if l.started {
		l.mu.Unlock()
		return false
	}
	actors := make([]*actor, len(l.actors))
	copy(actors, l.actors)
	l.started = true
	l.mu.Unlock()

	errCh := make(chan error, len(actors))
	for _, a := range actors {
		startActor(a, l.ctx, errCh)
	}

	// 监听 actor 错误：任意非 nil 立即触发退出
	go func() {
		for i := 0; i < len(actors); i++ {
			if err := <-errCh; err != nil {
				glog.Errorf(l.ctx, "actor exit abnormal: %v", err)
				l.Exit()
				return
			}
		}
	}()

	return true
}

// waitTrigger 阻塞等待触发源，随后执行退出编排。
func (l *LifeCycle) waitTrigger() {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, l.signals()...)
	defer signal.Stop(sigChan)

	select {
	case sig := <-sigChan:
		glog.Infof(l.ctx, "catch signal: %v, begin graceful shutdown", sig)
	case <-l.chExit:
		glog.Warnf(l.ctx, "trigger exit, begin graceful shutdown")
	}

	l.exit()
}

// exit 执行退出编排并退出进程。
func (l *LifeCycle) exit() {
	// watchdog 最先启动，覆盖整个编排过程
	l.startWatchdog()

	l.shutdown()
	os.Exit(0)
}

// shutdown 执行退出编排主体：广播退出 → 停并等待 actor → 按 stage 收尾 → flush 日志。
// 不含 watchdog 与进程退出，便于测试复用。
func (l *LifeCycle) shutdown() {
	// 标记退出编排已开始：之后再调用 RunHTTPServer 的实例不再登记等待
	// （Done() 已关闭，它会立即自行 Shutdown）。
	l.mu.Lock()
	l.shuttingDown = true
	l.mu.Unlock()

	// 广播退出信号，后台任务 / 消费者协作停止。
	// 必须同时关闭 Done() 并取消 Context()：无论触发源是信号、Exit() 还是
	// actor 出错，只等 Done() 的消费者（如 RunHTTPServer）都要能醒过来。
	l.broadcastExit()

	// 并发调用所有 actor 的 cancel，并等待其 run 真正收尾完成
	l.stopActors()
	l.waitActors()

	// 等待 goroutine 用法的 RunHTTPServer 完成 Shutdown：它们不是 actor，
	// waitActors 覆盖不到，不等的话 os.Exit(0) 会把在途请求掐断。
	l.httpWG.Wait()

	// 按 stage 顺序执行收尾
	if done := l.closers.run(); done != nil {
		<-done
	}

	if err := glog.Close(); err != nil {
		glog.Warnf(context.Background(), "lifecycle: close glog: %v", err)
	}
}

// trackHTTPServer 登记一个正在运行的 RunHTTPServer（goroutine 用法），返回的
// done 必须在 RunHTTPServer 返回（Shutdown 完成）后调用。
// shutdown 广播退出后会等待所有已登记的实例全部 Shutdown 完成，使 goroutine
// 用法与 actor 用法（waitActors）一样先 Shutdown 再退出。
//
// 退出编排已开始时不再登记（返回 no-op）：此时 Done() 已关闭，RunHTTPServer
// 会立即走 Shutdown，不存在还需要等的窗口。
func (l *LifeCycle) trackHTTPServer() func() {
	l.mu.Lock()
	if l.shuttingDown {
		l.mu.Unlock()
		return func() {}
	}
	l.httpWG.Add(1)
	l.mu.Unlock()
	return l.httpWG.Done
}

// signals 返回当前监听信号。
func (l *LifeCycle) signals() []os.Signal {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]os.Signal(nil), l.listenSigs...)
}

// stopActors 并发调用所有 actor 的 cancel。
func (l *LifeCycle) stopActors() {
	// 快照 actors，避免与并发注册竞态
	l.mu.Lock()
	actors := make([]*actor, len(l.actors))
	copy(actors, l.actors)
	l.mu.Unlock()

	var wg sync.WaitGroup
	for _, a := range actors {
		wg.Add(1)
		go func(a *actor) {
			defer wg.Done()
			stopActor(a)
		}(a)
	}
	wg.Wait()
}

// waitActors 等待所有已启动 actor 的 run 真正退出，保证其退出清理逻辑执行完毕。
// 若某 actor 既不监听 ctx 也未设置 cancel，则会一直阻塞，由 watchdog 超时兜底。
// 未启动的 actor（如直接调用 shutdown 的测试场景）会被跳过。
func (l *LifeCycle) waitActors() {
	// 快照 actors，避免与并发注册竞态
	l.mu.Lock()
	actors := make([]*actor, len(l.actors))
	copy(actors, l.actors)
	l.mu.Unlock()

	for _, a := range actors {
		if a.started.Load() {
			<-a.done
		}
	}
}

// startWatchdog 启动退出超时 watchdog：如果退出编排超过 timeout 仍未能正常结束
// （进程未通过正常路径 os.Exit(0) 退出），则强制 os.Exit(1) 兜底。
// timeout <= 0 表示不设超时（无限等待），不启动 watchdog。
// 一旦过程已通过 os.Exit(0) 结束，整个进程退出，该 goroutine 不再影响结果。
func (l *LifeCycle) startWatchdog() {
	timeout := l.Timeout()
	if timeout <= 0 {
		// 未配置超时：不兜底，完全依赖各收尾步骤自行返回
		return
	}

	go func() {
		time.Sleep(timeout)
		glog.Errorf(l.ctx, "graceful shutdown timeout after %v, force exit", timeout)
		os.Exit(1)
	}()
}

func closeCh(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

// closerFunc 将函数适配为 io.Closer。
type closerFunc func() error

// Close 实现 io.Closer。
func (f closerFunc) Close() error { return f() }
