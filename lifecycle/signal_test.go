package lifecycle

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// 信号退出的回归测试。
//
// Wait() 最终会 os.Exit，进程内无法断言退出码，只能用子进程：
// 父进程启动用「-test.run」复跑的当前测试二进制，子进程按环境变量进入对应
// 用法（RunHTTPServer 作为 actor，或 README 的 go RunHTTPServer 用法），
// 就绪后父进程发起一个在途请求并发送 SIGTERM，最后断言：
//   - 进程退出码为 0（不是 watchdog 的 1）
//   - 在途请求被完整处理（200）
//   - 没等 watchdog 的完整时长就退出了
const (
	// helperModeEnv 非空时，子进程测试进入 helper 分支；值为 actor / goroutine。
	helperModeEnv = "GOLIB_LIFECYCLE_SIGNAL_HELPER_MODE"

	helperHandlerDelay = 200 * time.Millisecond
	// helperWatchdog 故意设得很大：若信号路径没走到 Shutdown，会卡到 watchdog
	// 超时后被 os.Exit(1) 收掉，测试即失败（而不是碰巧 200 通过）。
	helperWatchdog = 10 * time.Second
)

// TestLifecycleSignalHelperProcess 不是常规测试，是信号退出测试的子进程入口。
// 父进程设置 helperModeEnv 后以 -test.run 复跑本测试。
func TestLifecycleSignalHelperProcess(t *testing.T) {
	mode := os.Getenv(helperModeEnv)
	if mode == "" {
		return
	}

	lc := New()
	lc.SetHTTPTimeout(2 * time.Second)
	lc.SetTimeout(helperWatchdog)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "listen:", err)
		os.Exit(2)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 告知父进程：请求已进入 handler（在途）。
		fmt.Println("HANDLER_STARTED")
		time.Sleep(helperHandlerDelay)
		w.WriteHeader(http.StatusOK)
	})}

	switch mode {
	case "actor":
		// 完成标准 1：RunHTTPServer 作为 actor。
		lc.AddActor("http", func(ctx context.Context) error {
			return RunHTTPServer(srv, WithLifeCycle(lc), WithListener(ln))
		}, nil)
	case "goroutine":
		// 完成标准 2：README 的普通 goroutine 用法。
		go func() { _ = RunHTTPServer(srv, WithLifeCycle(lc), WithListener(ln)) }()
	default:
		fmt.Fprintln(os.Stderr, "unknown helper mode:", mode)
		os.Exit(2)
	}

	// 告知父进程监听地址就绪。
	fmt.Println("READY " + ln.Addr().String())

	// 阻塞直至信号触发退出；Wait 内部会 os.Exit。
	lc.Wait()
}

// runSignalHelper 跑一遍子进程信号退出用例，返回从发出 SIGTERM 到子进程退出的耗时。
func runSignalHelper(t *testing.T, mode string) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestLifecycleSignalHelperProcess$")
	cmd.Env = append(os.Environ(), helperModeEnv+"="+mode)
	stdout, err := cmd.StdoutPipe()
	requireNoErr(t, err)
	var stderr strings.Builder
	cmd.Stderr = &stderr

	requireNoErr(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
		}
	}()
	// 兜底：万一子进程卡死，别把整个测试挂住。
	killTimer := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
	defer killTimer.Stop()

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	waitLine := func(prefix string) string {
		deadline := time.After(10 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("helper exited before %q; stderr=%s", prefix, stderr.String())
				}
				if strings.HasPrefix(line, prefix) {
					return line
				}
			case <-deadline:
				t.Fatalf("timeout waiting for %q; stderr=%s", prefix, stderr.String())
			}
		}
	}

	ready := waitLine("READY ")
	addr := strings.TrimSpace(strings.TrimPrefix(ready, "READY "))

	// 发起一个在途请求（handler 延时 helperHandlerDelay 后回 200）。
	type resp struct {
		status int
		err    error
	}
	respCh := make(chan resp, 1)
	go func() {
		r, err := http.Get("http://" + addr + "/")
		if err != nil {
			respCh <- resp{err: err}
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		respCh <- resp{status: r.StatusCode}
	}()

	// 等请求真的进入 handler，确认是「在途」时发信号。
	waitLine("HANDLER_STARTED")

	sigAt := time.Now()
	requireNoErr(t, cmd.Process.Signal(syscall.SIGTERM))

	waitErr := cmd.Wait()
	elapsed := time.Since(sigAt)

	// 在途请求必须被完整处理。
	select {
	case r := <-respCh:
		assert.NoError(t, r.err, "in-flight request should complete")
		assert.Equal(t, http.StatusOK, r.status)
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight request did not finish")
	}

	assert.NoError(t, waitErr, "helper should exit 0; stderr=%s", stderr.String())
	if cmd.ProcessState != nil {
		assert.Equal(t, 0, cmd.ProcessState.ExitCode(), "signal exit must not hit watchdog")
	}
	// 必须等完整个在途请求（handler 延时），说明 Shutdown 真的发生了。
	assert.GreaterOrEqual(t, elapsed, helperHandlerDelay-20*time.Millisecond)
	// 必须远早于 watchdog 的 10s（不然就是 watchdog 兜底的 exit 1）。
	assert.Less(t, elapsed, helperWatchdog/2)
}

// TestWait_Signal_ShutdownRunHTTPServerActor 回归：SIGTERM 触发 lc.Wait() 时，
// Done() 必须关闭，作为 actor 的 RunHTTPServer 走 Shutdown 优雅关闭：
// 在途请求完成、exit 0、不等 watchdog。
func TestWait_Signal_ShutdownRunHTTPServerActor(t *testing.T) {
	runSignalHelper(t, "actor")
}

// TestWait_Signal_ShutdownRunHTTPServerGoroutine 回归：README 的普通 goroutine 用法
// （go RunHTTPServer(srv) + lc.Wait()）在 SIGTERM 时同样先 Shutdown 再退出。
func TestWait_Signal_ShutdownRunHTTPServerGoroutine(t *testing.T) {
	runSignalHelper(t, "goroutine")
}

// TestShutdown_ClosesDoneChannel 回归：触发退出编排（信号路径走的就是 shutdown）
// 也必须关闭 Done()，与 Exit() 的契约一致。
func TestShutdown_ClosesDoneChannel(t *testing.T) {
	lc := New()
	lc.shutdown()
	select {
	case <-lc.Done():
	default:
		t.Fatal("Done() should be closed after shutdown (signal-triggered exit)")
	}
	select {
	case <-lc.Context().Done():
	default:
		t.Fatal("Context() should be cancelled after shutdown")
	}
	// 重复调用安全（closeCh 幂等）。
	closeCh(lc.chExit)
}
