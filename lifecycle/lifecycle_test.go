package lifecycle

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNew_Defaults(t *testing.T) {
	lc := New()
	assert.NotNil(t, lc.Context())
	assert.Equal(t, defaultExitTimeout, lc.Timeout())
	assert.Equal(t, defaultHTTPTimeout, lc.HTTPTimeout())
	assert.NotNil(t, lc.Done())
}

func TestSetAndGetTimeout(t *testing.T) {
	lc := New()
	lc.SetTimeout(20 * time.Second)
	assert.Equal(t, 20*time.Second, lc.Timeout())
	lc.SetHTTPTimeout(5 * time.Second)
	assert.Equal(t, 5*time.Second, lc.HTTPTimeout())
}

func TestExit_ClosesDoneChannel(t *testing.T) {
	lc := New()
	lc.Exit()
	select {
	case <-lc.Done():
	default:
		t.Fatal("Done() should be closed after Exit()")
	}
	lc.Exit() // 重复调用安全
}

func TestExit_ConcurrentIsIdempotent(t *testing.T) {
	const (
		rounds  = 100
		workers = 32
	)
	for round := 0; round < rounds; round++ {
		lc := New()
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				lc.Exit()
			}()
		}

		close(start)
		wg.Wait()

		select {
		case <-lc.Done():
		default:
			t.Fatalf("round %d: Done() should be closed after concurrent Exit calls", round)
		}
		assert.ErrorIs(t, context.Cause(lc.Context()), context.Canceled)
	}
}

func TestContext_CancelledOnExit(t *testing.T) {
	lc := New()
	lc.Exit()
	select {
	case <-lc.Context().Done():
	default:
		t.Fatal("context should be cancelled after exit")
	}
}

func TestCloser_ExecutesByStageOrder(t *testing.T) {
	lc := New()
	var mu sync.Mutex
	order := []int{}
	record := func(o int) {
		mu.Lock()
		order = append(order, o)
		mu.Unlock()
	}

	lc.AddCloseFunc(OrderStorage, func() error { record(OrderStorage); return nil })
	lc.AddCloseFunc(OrderServer, func() error { record(OrderServer); return nil })
	lc.AddCloseFunc(OrderApp, func() error { record(OrderApp); return nil })

	<-lc.closers.run()

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []int{OrderServer, OrderApp, OrderStorage}, order)
}

func TestCloser_SameStageRunsConcurrently(t *testing.T) {
	lc := New()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	nextStageDone := make(chan struct{})

	for i := 0; i < 2; i++ {
		lc.AddCloseFunc(OrderServer, func() error {
			started <- struct{}{}
			<-release
			return nil
		})
	}
	lc.AddCloseFunc(OrderApp, func() error {
		close(nextStageDone)
		return nil
	})

	done := lc.closers.run()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("same-stage closers should run concurrently")
		}
	}
	select {
	case <-nextStageDone:
		t.Fatal("next stage started before same-stage closers finished")
	default:
	}

	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("closers did not finish")
	}
	select {
	case <-nextStageDone:
	default:
		t.Fatal("next stage should run after previous stage finished")
	}
}

func TestCloser_AvoidsDoubleRun(t *testing.T) {
	lc := New()
	var count int32
	lc.AddCloseFunc(OrderServer, func() error {
		atomic.AddInt32(&count, 1)
		return nil
	})

	d1 := lc.closers.run()
	<-d1
	// 重复调用不再次执行
	lc.closers.run()
	time.Sleep(10 * time.Millisecond)
	assert.Equal(t, int32(1), atomic.LoadInt32(&count))
}

func TestCloser_SwallowsCloseErrors(t *testing.T) {
	lc := New()
	lc.AddCloseFunc(OrderServer, func() error { return errors.New("boom") })
	<-lc.closers.run() // 不应 panic
}

func TestRecoverFunc_CapturesPanic(t *testing.T) {
	run := RecoverFunc(func(ctx context.Context) error {
		panic("intentional panic")
	})
	err := run(context.Background())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "panic")
}

func TestStartActor_PropagatesError(t *testing.T) {
	lc := New()
	wantErr := errors.New("actor failed")
	lc.AddActor("fail", func(ctx context.Context) error { return wantErr }, nil)

	errCh := make(chan error, 1)
	startActor(lc.actors[0], lc.ctx, errCh)
	err := <-errCh
	assert.ErrorIs(t, err, wantErr)
	// 错误应携带 actor 名字，便于定位
	assert.Contains(t, err.Error(), `"fail"`)
}

func TestStartActor_HonorsContextCancellation(t *testing.T) {
	lc := New()
	stopped := make(chan struct{})
	lc.AddActor("worker", func(ctx context.Context) error {
		<-ctx.Done()
		close(stopped)
		return nil
	}, nil)

	errCh := make(chan error, 1)
	startActor(lc.actors[0], lc.ctx, errCh)

	lc.Exit() // 触发 ctx 取消
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("actor did not stop on context cancellation")
	}
	select {
	case err := <-errCh:
		assert.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("actor did not report completion")
	}
}

func TestCancel_InvokedOnStopActor(t *testing.T) {
	lc := New()
	cancelled := make(chan struct{})
	lc.AddActor("c", func(ctx context.Context) error { return nil }, func() { close(cancelled) })
	lc.stopActors()
	select {
	case <-cancelled:
	default:
		t.Fatal("cancel should be invoked during stopActors")
	}
}

func TestPanicErr(t *testing.T) {
	errText := panicErr("oops").Error()
	assert.Contains(t, errText, "oops")
	assert.Contains(t, errText, "goroutine")
	err := errors.New("e1")
	assert.ErrorIs(t, panicErr(err), err)
	assert.NotNil(t, panicErr(struct{}{}))
}

func TestSetInstance(t *testing.T) {
	lc := New()
	SetInstance(lc)
	assert.Same(t, lc, Default())
	SetInstance(nil)
	assert.NotSame(t, lc, Default())
}

func TestExit_CancelsContext(t *testing.T) {
	lc := New()
	lc.Exit()
	select {
	case <-lc.Context().Done():
	default:
		t.Fatal("context should be cancelled after Exit()")
	}
}

func TestAddActor_AfterStartIgnored(t *testing.T) {
	lc := New()
	lc.startActors()
	lc.AddActor("late", func(ctx context.Context) error { return nil }, nil)
	assert.Len(t, lc.actors, 0)
}

func TestCloser_AddAfterStartIgnored(t *testing.T) {
	lc := New()
	<-lc.closers.run()
	var called int32
	lc.AddCloseFunc(OrderServer, func() error {
		atomic.AddInt32(&called, 1)
		return nil
	})
	time.Sleep(10 * time.Millisecond)
	assert.Equal(t, int32(0), atomic.LoadInt32(&called))
}

// TestShutdown_EndToEnd 端到端验证退出编排：
// shutdown 会等待 actor 的收尾逻辑执行完毕，且 closers 按 stage 顺序执行。
func TestShutdown_EndToEnd(t *testing.T) {
	lc := New()
	var mu sync.Mutex
	var order []string
	record := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}

	// actor：收到 ctx 取消后执行清理逻辑（模拟刷缓冲 / 关连接）
	cleaned := make(chan struct{})
	lc.AddActor("worker", func(ctx context.Context) error {
		<-ctx.Done()
		record("actor-cleanup")
		close(cleaned)
		return nil
	}, nil)

	lc.AddCloseFunc(OrderStorage, func() error { record("close-storage"); return nil })
	lc.AddCloseFunc(OrderServer, func() error { record("close-server"); return nil })

	lc.startActors()
	lc.Exit()
	lc.shutdown()

	// shutdown 返回前 actor 的收尾必须已执行完毕
	select {
	case <-cleaned:
	default:
		t.Fatal("actor cleanup should have completed before shutdown returns")
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"actor-cleanup", "close-server", "close-storage"}, order)
}

func TestWaitActors_IgnoresNotStarted(t *testing.T) {
	lc := New()
	lc.AddActor("w", func(ctx context.Context) error { return nil }, nil)
	// 未调用 startActors 时不启动 actor；waitActors 对未启动的 actor 也不应卡死
	lc.stopActors()
	lc.waitActors()
}

// --- HTTP 优雅收尾 ---

func TestRunHTTPServer_ShutdownGracefully(t *testing.T) {
	lc := New()
	lc.SetHTTPTimeout(2 * time.Second)

	started := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(50 * time.Millisecond) // 在途请求
		w.WriteHeader(http.StatusOK)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	requireNoErr(t, err)
	srv := &http.Server{Handler: handler}

	var runErr error
	done := make(chan struct{})
	go func() {
		runErr = RunHTTPServer(srv, WithLifeCycle(lc), WithListener(ln))
		close(done)
	}()

	// 发起一个慢请求，置于在途
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	<-started

	before := time.Now()
	lc.Exit() // 触发退出

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("RunHTTPServer did not return after Exit()")
	}
	assert.NoError(t, runErr)
	// 等待在途请求完成（50ms）后才关闭，验证优雅收尾耗时 >= 在途请求时长
	assert.GreaterOrEqual(t, time.Since(before), 40*time.Millisecond)
	_ = ln.Close()
}

func TestRunHTTPServer_UsesDefaultInstance(t *testing.T) {
	// 验证 option 应用逻辑：WithLifeCycle 会覆盖回退的 Default()。
	l := &httpServerHandler{lc: Default()}
	lc := New()
	WithLifeCycle(lc)(l)
	assert.Same(t, lc, l.lc)
}

func TestRunHTTPServer_ServeError(t *testing.T) {
	lc := New()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	requireNoErr(t, err)
	srv := &http.Server{}

	done := make(chan error, 1)
	go func() { done <- RunHTTPServer(srv, WithLifeCycle(lc), WithListener(ln)) }()

	// 外部关闭监听器 → Serve 返回错误，RunHTTPServer 应将其透传
	ln.Close()
	select {
	case err := <-done:
		assert.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("RunHTTPServer did not return on serve error")
	}
}

func TestRunHTTPServer_UnexpectedClose(t *testing.T) {
	lc := New()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	requireNoErr(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})}

	done := make(chan error, 1)
	go func() { done <- RunHTTPServer(srv, WithLifeCycle(lc), WithListener(ln)) }()

	// 生命周期未退出时服务被外部 Close → 应报"意外关闭"
	srv.Close()
	select {
	case err := <-done:
		assert.ErrorContains(t, err, "closed unexpectedly")
	case <-time.After(3 * time.Second):
		t.Fatal("RunHTTPServer did not return on unexpected close")
	}
}

func TestAddHTTPServer_StartFailureTriggersExit(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	requireNoErr(t, err)
	defer occupied.Close()

	lc := New()
	lc.SetTimeout(2 * time.Second)
	lc.AddHTTPServer("http", &http.Server{Addr: occupied.Addr().String()})

	err = lc.Run(context.Background())
	assert.Error(t, err)
}

func TestRunHTTPServer_GoroutineStartFailureTriggersExit(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	requireNoErr(t, err)
	defer occupied.Close()

	lc := New()
	lc.SetTimeout(2 * time.Second)
	srv := &http.Server{Addr: occupied.Addr().String()}
	go func() {
		_ = RunHTTPServer(srv, WithLifeCycle(lc))
	}()

	err = lc.Run(context.Background())
	assert.Error(t, err)
}

func TestRunHTTPServer_ShutdownTimeoutClosesConnections(t *testing.T) {
	lc := New()
	lc.SetHTTPTimeout(50 * time.Millisecond)
	lc.SetTimeout(time.Second)

	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	var startOnce sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(started) })
		<-release
		w.WriteHeader(http.StatusOK)
		close(finished)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	requireNoErr(t, err)
	srv := &http.Server{Handler: handler}

	runDone := make(chan error, 1)
	go func() {
		runDone <- RunHTTPServer(srv, WithLifeCycle(lc), WithListener(ln))
	}()

	requestDone := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if resp != nil {
			_ = resp.Body.Close()
		}
		requestDone <- err
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not enter handler")
	}
	lc.Exit()

	select {
	case err := <-runDone:
		assert.ErrorIs(t, err, ErrShutdownTimeout)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(2 * time.Second):
		t.Fatal("RunHTTPServer did not return on shutdown timeout")
	}
	select {
	case <-finished:
		t.Fatal("handler that ignores cancellation should still be running after timeout")
	default:
	}
	select {
	case err := <-requestDone:
		assert.Error(t, err, "in-flight connection should be closed on timeout")
	case <-time.After(2 * time.Second):
		t.Fatal("client connection was not closed after shutdown timeout")
	}

	close(release)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("handler did not finish after release")
	}
}

func TestRun_HTTPServerTimeoutSkipsClosers(t *testing.T) {
	lc := New()
	lc.SetHTTPTimeout(50 * time.Millisecond)
	lc.SetTimeout(2 * time.Second)

	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		close(finished)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	requireNoErr(t, err)
	lc.AddHTTPServer("http", &http.Server{Handler: handler}, WithListener(ln))

	var closerCalls atomic.Int32
	lc.AddCloseFunc(OrderStorage, func() error {
		closerCalls.Add(1)
		return nil
	})

	runDone := make(chan error, 1)
	go func() {
		runDone <- lc.Run(context.Background())
	}()
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if resp != nil {
			_ = resp.Body.Close()
		}
		_ = err
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not enter handler")
	}
	lc.Exit()

	select {
	case err := <-runDone:
		assert.ErrorIs(t, err, ErrShutdownTimeout)
		assert.Zero(t, closerCalls.Load(), "resource closers must not run while a timed-out handler may still run")
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return on HTTP shutdown timeout")
	}

	close(release)
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("handler did not finish after release")
	}
}

func requireNoErr(t *testing.T, err error) {
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
