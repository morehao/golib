package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Wait() 会直接 os.Exit，因此退出码只能通过子进程验证。
const exitHelperModeEnv = "GOLIB_LIFECYCLE_EXIT_HELPER_MODE"

// TestLifecycleExitHelperProcess 是退出码测试的子进程入口。
func TestLifecycleExitHelperProcess(t *testing.T) {
	mode := os.Getenv(exitHelperModeEnv)
	if mode == "" {
		return
	}

	lc := New()
	lc.SetTimeout(10 * time.Second)

	switch mode {
	case "manual_exit":
		lc.Exit()
		lc.Wait()
	case "actor_error":
		lc.AddActor("fail", func(ctx context.Context) error {
			return errors.New("actor failed")
		}, nil)
		lc.Wait()
	case "actor_panic":
		lc.AddActor("panic", func(ctx context.Context) error {
			panic("actor panicked")
		}, nil)
		lc.Wait()
	case "watchdog":
		lc.SetTimeout(100 * time.Millisecond)
		lc.AddCloseFunc(OrderServer, func() error {
			select {}
		})
		lc.Exit()
		lc.Wait()
	case "http_start_failure":
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			fmt.Fprintln(os.Stderr, "listen:", err)
			os.Exit(2)
		}
		defer ln.Close()
		lc.AddHTTPServer("http", &http.Server{Addr: ln.Addr().String()})
		lc.Wait()
	default:
		fmt.Fprintln(os.Stderr, "unknown helper mode:", mode)
		os.Exit(2)
	}
}

func runExitHelper(t *testing.T, mode string, timeout time.Duration) (int, string) {
	t.Helper()

	cmd := exec.Command(os.Args[0], "-test.run=^TestLifecycleExitHelperProcess$")
	cmd.Env = append(os.Environ(), exitHelperModeEnv+"="+mode)
	var stderr strings.Builder
	cmd.Stderr = &stderr

	requireNoErr(t, cmd.Start())
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("helper mode %q timed out; stderr=%s", mode, stderr.String())
	}

	if waitErr == nil {
		return 0, stderr.String()
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode(), stderr.String()
	}
	t.Fatalf("wait helper mode %q: %v; stderr=%s", mode, waitErr, stderr.String())
	return 0, stderr.String()
}

func TestWait_ActorErrorExitCode1(t *testing.T) {
	code, stderr := runExitHelper(t, "actor_error", 5*time.Second)
	assert.Equal(t, 1, code, "actor error must exit with code 1; stderr=%s", stderr)
}

func TestWait_ActorPanicExitCode1(t *testing.T) {
	code, stderr := runExitHelper(t, "actor_panic", 5*time.Second)
	assert.Equal(t, 1, code, "actor panic must exit with code 1; stderr=%s", stderr)
}

func TestWait_ManualExitCode0(t *testing.T) {
	code, stderr := runExitHelper(t, "manual_exit", 5*time.Second)
	assert.Equal(t, 0, code, "manual Exit must exit with code 0; stderr=%s", stderr)
}

func TestWait_ShutdownTimeoutExitCode1(t *testing.T) {
	code, stderr := runExitHelper(t, "watchdog", 5*time.Second)
	assert.Equal(t, 1, code, "shutdown timeout must exit with code 1; stderr=%s", stderr)
}

func TestWait_HTTPStartFailureExitCode1(t *testing.T) {
	code, stderr := runExitHelper(t, "http_start_failure", 5*time.Second)
	assert.Equal(t, 1, code, "HTTP startup failure must exit with code 1; stderr=%s", stderr)
}
