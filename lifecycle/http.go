package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// HTTPOption 配置 HTTP 优雅关闭的可选参数。
type HTTPOption func(*httpServerHandler)

type httpServerHandler struct {
	lc          *LifeCycle
	httpTimeout time.Duration
	listener    net.Listener
}

// WithHTTPTimeout 单独为某次 RunHTTPServer 指定宽限时间；
// 未指定时使用生命周期实例的 HTTPTimeout()。
func WithHTTPTimeout(d time.Duration) HTTPOption {
	return func(h *httpServerHandler) {
		h.httpTimeout = d
	}
}

// WithLifeCycle 为 RunHTTPServer 指定生命周期实例；未指定时使用 Default()。
func WithLifeCycle(lc *LifeCycle) HTTPOption {
	return func(h *httpServerHandler) {
		h.lc = lc
	}
}

// WithListener 指定一个已绑定的监听器（如编译期无法预先获取端口，或需要复用 net.Listener
// 的场景）。未指定时使用 srv.Addr 通过 ListenAndServe 绑定。
func WithListener(ln net.Listener) HTTPOption {
	return func(h *httpServerHandler) {
		h.listener = ln
	}
}

// AddHTTPServer 将 http.Server 作为 actor 接入生命周期。
//
// 监听失败、非生命周期触发的服务关闭、HTTP Shutdown 超时都会返回 error，
// 从而触发整体退出；退出时会等待 RunHTTPServer 完成 Shutdown 后再释放后续资源。
func (l *LifeCycle) AddHTTPServer(name string, srv *http.Server, opts ...HTTPOption) {
	if l == nil || srv == nil {
		return
	}
	opts = append(append([]HTTPOption(nil), opts...), WithLifeCycle(l))
	l.AddActor(name, func(context.Context) error {
		return RunHTTPServer(srv, opts...)
	}, nil)
}

// RunHTTPServer 启动一个 http.Server，并在生命周期退出时调用 Shutdown 优雅关闭。
//
// 与裸 http.ListenAndServe 的区别：退出时会等待宽限时间内所有在途请求处理完毕，
// 而后关闭连接，避免部署更新时掐断正在处理的请求。可通过 WithListener 传入预绑定
// 监听器；否则使用 srv.Addr 自行绑定。
//
// 注意：不要再把同一个 srv 注册为 lifecycle 的 OrderServer closer
// （AddCloser/AddCloseFunc），否则会与内部的 Shutdown 编排重复关闭。
//
// 推荐通过 AddHTTPServer 接入生命周期。直接调用时返回时机为 HTTP server 已确定
// 关闭（Shutdown 完成）或监听/运行出错；服务异常会通知生命周期触发退出。
// 退出编排会等待所有运行中的 RunHTTPServer 完成 Shutdown 后才继续，因此放在
// goroutine 中配合 Run/Wait 的旧用法仍然可用，并保证先 Shutdown 再释放后续资源。
func RunHTTPServer(srv *http.Server, opts ...HTTPOption) (err error) {
	h := &httpServerHandler{lc: Default()}
	for _, opt := range opts {
		opt(h)
	}

	lc := h.lc
	if lc == nil {
		lc = Default()
	}
	if srv == nil {
		return errors.New("lifecycle: nil http server")
	}
	timeout := h.httpTimeout
	if timeout <= 0 {
		timeout = lc.HTTPTimeout()
	}

	// 登记为退出编排要等待的 HTTP server（goroutine 用法），返回后注销。
	defer lc.trackHTTPServer()()
	// 服务异常需要主动通知生命周期，避免 goroutine 用法只把错误交给调用方后
	// 主流程仍阻塞在 Wait/Run 上。
	defer func() {
		if err != nil {
			lc.fail(err)
		}
	}()

	serve := srv.ListenAndServe
	if h.listener != nil {
		serve = func() error { return srv.Serve(h.listener) }
	}

	errCh := make(chan error, 1)
	go func() {
		if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil // ErrServerClosed：由 Shutdown/Close 触发的正常关闭
	}()

	defer func() { _ = srv.Close() }() // 兜底，确保返回时监听已关闭

	for {
		select {
		case <-lc.Done():
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			shutdownErr := srv.Shutdown(ctx)
			cancel()
			if shutdownErr == nil {
				return nil
			}
			if errors.Is(shutdownErr, context.DeadlineExceeded) {
				return fmt.Errorf("%w: http server shutdown: %w", ErrShutdownTimeout, shutdownErr)
			}
			return fmt.Errorf("lifecycle: http server shutdown: %w", shutdownErr)

		case err := <-errCh:
			if err != nil {
				return err
			}
			// serve 以 ErrServerClosed 返回：若生命周期恰在此刻退出，优先走优雅关闭，
			// 避免与 Shutdown 竞争时误报"意外关闭"。
			select {
			case <-lc.Done():
				continue
			default:
				return fmt.Errorf("lifecycle: http server closed unexpectedly")
			}
		}
	}
}
