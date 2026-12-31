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
	"errors"
	"fmt"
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

// ErrShutdownTimeout 表示退出编排或 HTTP 优雅关闭超过配置的宽限时间。
var ErrShutdownTimeout = errors.New("lifecycle: shutdown timeout")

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
	ctx    context.Context
	cancel context.CancelCauseFunc

	exitOnce sync.Once

	mu      sync.Mutex
	started bool
	// shuttingDown 表示退出编排已开始：此后再登记的 HTTP waiter 不再等待，
	// 避免与 httpWG.Wait 产生 Add/Wait 竞态（此时 Done() 已关闭，server 会自行 Shutdown）。
	shuttingDown bool
	// exitErr 是触发退出的异常原因；正常 Exit / 信号 / 外部 ctx 取消时为空。
	exitErr error
	// shutdownErr 是进入退出编排后产生的异常（如 HTTP 收尾超时、cancel panic）。
	shutdownErr error
	// monitorDone 在所有 actor 结果被错误监听方处理完后关闭。
	monitorDone chan struct{}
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
	ctx, cancel := context.WithCancelCause(context.Background())
	return &LifeCycle{
		ctx:         ctx,
		cancel:      cancel,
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
// 外部调用方无法取消它，只能监听退出信号；异常退出原因可通过 context.Cause 获取。
// 任何退出触发源（信号、Exit()、actor 出错）都会取消它。
func (l *LifeCycle) Context() context.Context {
	return l.ctx
}

// Done 返回退出通知 channel，触发退出后关闭。
// 与 Context() 是同一份退出广播的两个视图：任何退出触发源（信号、Exit()、
// actor 出错）都会关闭它，只监听 Done() 的消费者与监听 Context().Done() 的
// 消费者在同一时刻被唤醒。
func (l *LifeCycle) Done() <-chan struct{} {
	return l.ctx.Done()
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
// 生命周期启动（Run/Wait）之后注册会被忽略并记录警告。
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
	l.triggerExit(nil)
}

// Wait 阻塞直至退出（收到信号、Exit() 或 actor 出错），随后执行收尾并退出进程。
//
// 主动 Exit、系统信号等正常退出以 os.Exit(0) 结束；actor error/panic、HTTP
// 启动失败或收尾超时以 os.Exit(1) 结束。Wait 直接退出进程，调用方的 defer 不会执行；
// 需要保留调用方 defer 或自行决定退出方式时使用 Run。
// 重复调用无效（仅首次生效）。
func (l *LifeCycle) Wait() {
	started, err := l.run(context.Background())
	if !started {
		return
	}
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// Run 阻塞直至退出并执行完整收尾，返回异常原因；正常退出返回 nil。
//
// 系统信号、Exit() 或传入 ctx 被取消都会触发正常退出。actor 返回 error/panic、
// HTTP 服务启动或运行失败、收尾超时返回非 nil error。
// Run 不调用 os.Exit，调用方的 defer 与后续清理逻辑可以正常执行。
// 与 Wait 一样，重复调用仅首次生效，后续调用直接返回 nil。
func (l *LifeCycle) Run(ctx context.Context) error {
	_, err := l.run(ctx)
	return err
}

// run 注册信号、启动 actor 并等待触发源。
// 返回的 started 表示本次调用是否真正启动了生命周期。
func (l *LifeCycle) run(triggerCtx context.Context) (started bool, err error) {
	if triggerCtx == nil {
		triggerCtx = context.Background()
	}

	// 信号监听必须先于 actor 启动，避免 actor 启动窗口内收到的信号走默认处理。
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, l.signals()...)
	defer signal.Stop(sigChan)

	if !l.startActors() {
		return false, nil
	}

	select {
	case sig := <-sigChan:
		glog.Infof(l.ctx, "catch signal: %v, begin graceful shutdown", sig)
		l.triggerExit(nil)
	case <-triggerCtx.Done():
		l.triggerExit(nil)
	case <-l.ctx.Done():
	}

	return true, l.waitShutdown()
}

// triggerExit 只执行一次退出广播；cause 为 nil 表示正常退出。
func (l *LifeCycle) triggerExit(cause error) bool {
	triggered := false
	l.exitOnce.Do(func() {
		triggered = true
		if cause != nil {
			l.mu.Lock()
			l.exitErr = cause
			l.mu.Unlock()
		}
		l.cancel(cause)
	})
	return triggered
}

// fail 报告一个异常：尚未退出时作为退出原因触发退出，否则记录为收尾异常。
func (l *LifeCycle) fail(err error) {
	if err == nil {
		return
	}
	if !l.triggerExit(err) {
		l.recordShutdownError(err)
	}
}

func (l *LifeCycle) recordShutdownError(err error) {
	if err == nil {
		return
	}
	l.mu.Lock()
	if l.shutdownErr == nil {
		l.shutdownErr = err
	}
	l.mu.Unlock()
}

func (l *LifeCycle) resultError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.exitErr != nil {
		return l.exitErr
	}
	return l.shutdownErr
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
	monitorDone := make(chan struct{})
	l.monitorDone = monitorDone
	l.started = true
	l.mu.Unlock()

	if len(actors) == 0 {
		close(monitorDone)
		return true
	}

	errCh := make(chan error, len(actors))
	for _, a := range actors {
		startActor(a, l.ctx, errCh)
	}
	go l.monitorActors(len(actors), errCh, monitorDone)

	return true
}

// monitorActors 收集 actor 结果并传播异常。
// 退出触发后的 context.Canceled 属于正常协作停止，不覆盖正常退出原因。
func (l *LifeCycle) monitorActors(total int, errCh <-chan error, done chan<- struct{}) {
	defer close(done)
	for i := 0; i < total; i++ {
		err := <-errCh
		if err == nil {
			continue
		}
		if l.ctx.Err() != nil && errors.Is(err, context.Canceled) {
			continue
		}
		glog.Errorf(l.ctx, "lifecycle: actor exit abnormal: %v", err)
		l.fail(err)
	}
}

// waitShutdown 启动退出编排并等待其完成；超时返回 ErrShutdownTimeout。
func (l *LifeCycle) waitShutdown() error {
	done := make(chan error, 1)
	go func() {
		done <- l.shutdown()
	}()

	timeout := l.Timeout()
	if timeout <= 0 {
		return <-done
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		timeoutErr := fmt.Errorf("%w after %v", ErrShutdownTimeout, timeout)
		glog.Errorf(context.Background(), "lifecycle: graceful shutdown timeout after %v", timeout)
		l.recordShutdownError(timeoutErr)
		return l.resultError()
	}
}

// shutdown 执行退出编排主体：广播退出 → 停并等待 actor → 按 stage 收尾 → flush 日志。
// 不含总超时与进程退出，便于测试复用。
func (l *LifeCycle) shutdown() error {
	// 标记退出编排已开始：之后再调用 RunHTTPServer 的实例不再登记等待
	// （Done() 已关闭，它会立即自行 Shutdown）。
	l.mu.Lock()
	l.shuttingDown = true
	monitorDone := l.monitorDone
	l.mu.Unlock()

	// 广播退出信号，后台任务 / 消费者协作停止。
	l.triggerExit(nil)

	// 并发调用所有 actor 的 cancel，并等待其 run 真正收尾完成
	l.stopActors()
	l.waitActors()
	if monitorDone != nil {
		<-monitorDone
	}

	// 等待 goroutine 用法的 RunHTTPServer 完成 Shutdown：它们不是 actor，
	// waitActors 覆盖不到，不等的话退出进程会把在途请求掐断。
	l.httpWG.Wait()

	// 收尾已超时说明可能仍有无法强制终止的 handler / actor 在运行，
	// 此时不再释放 DB 等依赖资源，避免与运行中的业务逻辑产生 use-after-close。
	err := l.resultError()
	if err == nil || !errors.Is(err, ErrShutdownTimeout) {
		// 按 stage 顺序执行收尾
		if done := l.closers.run(); done != nil {
			<-done
		}
	}

	if closeErr := glog.Close(); closeErr != nil {
		glog.Warnf(context.Background(), "lifecycle: close glog: %v", closeErr)
	}
	return l.resultError()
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
			stopActor(l, a)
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

// closerFunc 将函数适配为 io.Closer。
type closerFunc func() error

// Close 实现 io.Closer。
func (f closerFunc) Close() error { return f() }
