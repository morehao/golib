package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRun_ReturnsToCallerAndRunsDeferredCleanup(t *testing.T) {
	lc := New()
	lc.SetTimeout(time.Second)
	lc.Exit()

	deferred := false
	err := func() error {
		defer func() { deferred = true }()
		return lc.Run(context.Background())
	}()

	assert.NoError(t, err)
	assert.True(t, deferred, "Run must return so caller defers can execute")
}

func TestRun_ContextCancellationIsNormalExit(t *testing.T) {
	lc := New()
	lc.SetTimeout(time.Second)
	lc.AddActor("worker", func(ctx context.Context) error {
		<-ctx.Done()
		return fmt.Errorf("worker stop: %w", ctx.Err())
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	assert.NoError(t, lc.Run(ctx))
	assert.ErrorIs(t, context.Cause(lc.Context()), context.Canceled)
}

func TestRun_ActorErrorReturnsError(t *testing.T) {
	lc := New()
	lc.SetTimeout(time.Second)
	wantErr := errors.New("actor failed")
	lc.AddActor("fail", func(ctx context.Context) error {
		return wantErr
	}, nil)

	err := lc.Run(context.Background())
	assert.ErrorIs(t, err, wantErr)
	assert.Contains(t, err.Error(), `"fail"`)
}

func TestRun_ActorPanicReturnsErrorWithStack(t *testing.T) {
	lc := New()
	lc.SetTimeout(time.Second)
	lc.AddActor("panic", func(ctx context.Context) error {
		panic("actor panicked")
	}, nil)

	err := lc.Run(context.Background())
	assert.ErrorContains(t, err, "actor panicked")
	assert.ErrorContains(t, err, "goroutine")
}

func TestRun_CancelPanicReturnsErrorWithStack(t *testing.T) {
	lc := New()
	lc.SetTimeout(time.Second)
	lc.AddActor("worker", func(ctx context.Context) error {
		<-ctx.Done()
		return nil
	}, func() {
		panic("cancel panicked")
	})
	lc.Exit()

	err := lc.Run(context.Background())
	assert.ErrorContains(t, err, "cancel panic")
	assert.ErrorContains(t, err, "cancel panicked")
	assert.ErrorContains(t, err, "goroutine")
}

func TestRun_ShutdownTimeoutReturnsError(t *testing.T) {
	lc := New()
	lc.SetTimeout(50 * time.Millisecond)

	release := make(chan struct{})
	actorDone := make(chan struct{})
	lc.AddActor("stuck", func(ctx context.Context) error {
		<-release
		close(actorDone)
		return nil
	}, nil)
	lc.Exit()

	start := time.Now()
	err := lc.Run(context.Background())
	elapsed := time.Since(start)

	assert.ErrorIs(t, err, ErrShutdownTimeout)
	assert.Less(t, elapsed, time.Second)
	select {
	case <-actorDone:
		t.Fatal("actor should still be blocked when Run returns on timeout")
	default:
	}

	close(release)
	select {
	case <-actorDone:
	case <-time.After(time.Second):
		t.Fatal("actor did not exit after release")
	}
}
