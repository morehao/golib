package rabbitmq

import (
	"context"
	"sync"
	"testing"

	"github.com/morehao/golib/glog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// brokerLogFakeLogger 实现 glog.Logger，仅记录各写方法收到的消息，便于断言桥接路由。
type brokerLogFakeLogger struct {
	mu     sync.Mutex
	infos  []string
	warns  []string
	errors []string
	debgs  []string
}

func (f *brokerLogFakeLogger) Debugw(_ context.Context, msg string, _ ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.debgs = append(f.debgs, msg)
}
func (f *brokerLogFakeLogger) Infow(_ context.Context, msg string, _ ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.infos = append(f.infos, msg)
}
func (f *brokerLogFakeLogger) Warnw(_ context.Context, msg string, _ ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.warns = append(f.warns, msg)
}
func (f *brokerLogFakeLogger) Errorw(_ context.Context, msg string, _ ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errors = append(f.errors, msg)
}

// 其余接口方法占位。
func (f *brokerLogFakeLogger) Debug(context.Context, ...any)          {}
func (f *brokerLogFakeLogger) Debugf(context.Context, string, ...any) {}
func (f *brokerLogFakeLogger) Info(context.Context, ...any)           {}
func (f *brokerLogFakeLogger) Infof(context.Context, string, ...any)  {}
func (f *brokerLogFakeLogger) Warn(context.Context, ...any)           {}
func (f *brokerLogFakeLogger) Warnf(context.Context, string, ...any)  {}
func (f *brokerLogFakeLogger) Error(context.Context, ...any)          {}
func (f *brokerLogFakeLogger) Errorf(context.Context, string, ...any) {}
func (f *brokerLogFakeLogger) Panic(context.Context, ...any)          {}
func (f *brokerLogFakeLogger) Panicf(context.Context, string, ...any) {}
func (f *brokerLogFakeLogger) Panicw(context.Context, string, ...any) {}
func (f *brokerLogFakeLogger) Fatal(context.Context, ...any)          {}
func (f *brokerLogFakeLogger) Fatalf(context.Context, string, ...any) {}
func (f *brokerLogFakeLogger) Fatalw(context.Context, string, ...any) {}
func (f *brokerLogFakeLogger) With(...any) glog.Logger                { return f }
func (f *brokerLogFakeLogger) Close() error                           { return nil }
func (f *brokerLogFakeLogger) GetConfig() *glog.LogConfig             { return nil }

var _ glog.Logger = (*brokerLogFakeLogger)(nil)

// TestBrokerLogAMQPRouting 验证 amqp091 适配器把 Printf 路由到 glog（含 error 升 Warn）。
func TestBrokerLogAMQPRouting(t *testing.T) {
	f := &brokerLogFakeLogger{}
	a := &amqpLogAdapter{logger: f}
	a.Printf("normal %s", "msg")
	a.Printf("send error: %v", "boom")
	require.Len(t, f.infos, 1)
	require.Len(t, f.warns, 1)
	assert.Contains(t, f.infos[0], "normal")
	assert.Contains(t, f.warns[0], "error")
}

// TestSetBrokerInternalLogNilDoesNotPanic 验证复位（nil）不 panic，且不误伤后续设置。
func TestSetBrokerInternalLogNilDoesNotPanic(t *testing.T) {
	t.Cleanup(func() { SetBrokerInternalLog(nil) })

	assert.NotPanics(t, func() { SetBrokerInternalLog(nil) })
	f := &brokerLogFakeLogger{}
	assert.NotPanics(t, func() { SetBrokerInternalLog(f) })
	assert.NotPanics(t, func() { SetBrokerInternalLog(nil) })
}
