package rocketmq

import (
	"context"
	"sync"

	"github.com/apache/rocketmq-client-go/v2/rlog"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/mqaccess"
)

// SetBrokerInternalLog 把 RocketMQ 官方客户端内部的诊断日志桥接到指定的 glog.Logger。
//
// 定位：mqaccess 自己打的「操作日志」由 Logger.Record 负责，而 rocketmq 内部还会打
// 「库自身状态/报错」日志（rebalance、offset 异常……），默认打到 stderr。本函数把这类
// 内部日志导进 glog，补上「库内部异常也不瞎」的盲区。
//
// 本函数放在 rocketmq 子包（而非顶层 mqaccess），使只使用其他引擎的调用方不会被引入
// rocketmq-client-go。
//
// 语义与约束：
//   - 显式 opt-in：不调用本函数时 rlog 保持默认行为（打 stderr）。
//   - 进程级全局：rlog.SetLogger 是进程级全局设置、非并发安全，必须在应用启动阶段
//     调用一次（勿在运行中反复切换）。
//   - 传 nil 表示「静默」：rlog 无 GetLogger，无法取回其默认 stderr logger，故置为丢弃 logger。
//   - 多次调用会覆盖前一次设置；内部使用互斥量串行化，避免并发写全局变量。
//
// 桥接进来的日志带 db.system=mq 与 mq.engine=rocketmq 标签，与业务操作日志区分。
// 级别映射：按其 Debug/Info/Warning/Error/Fatal 映射到 glog 对应级别。
func SetBrokerInternalLog(logger glog.Logger) {
	brokerLogMu.Lock()
	defer brokerLogMu.Unlock()

	if logger == nil {
		rlog.SetLogger(discardRocketMQLogger{})
		return
	}
	rlog.SetLogger(&rocketmqLogAdapter{logger: logger})
}

// brokerLogMu 串行化对 rlog 全局 logger 的设置，避免并发写。
var brokerLogMu sync.Mutex

// rocketmqLogAdapter 把 rlog 的内部日志映射到 glog（保留其级别与结构化字段）。
type rocketmqLogAdapter struct {
	logger glog.Logger
}

func (r *rocketmqLogAdapter) kvs(fields map[string]interface{}) []any {
	kvs := make([]any, 0, len(fields)+4)
	kvs = append(kvs, mqaccess.KeyMqSystem, "mq", mqaccess.KeyMqEngine, "rocketmq")
	for k, v := range fields {
		kvs = append(kvs, k, v)
	}
	return kvs
}

func (r *rocketmqLogAdapter) Debug(msg string, fields map[string]interface{}) {
	if r == nil || r.logger == nil {
		return
	}
	r.logger.Debugw(context.Background(), msg, r.kvs(fields)...)
}

func (r *rocketmqLogAdapter) Info(msg string, fields map[string]interface{}) {
	if r == nil || r.logger == nil {
		return
	}
	r.logger.Infow(context.Background(), msg, r.kvs(fields)...)
}

func (r *rocketmqLogAdapter) Warning(msg string, fields map[string]interface{}) {
	if r == nil || r.logger == nil {
		return
	}
	r.logger.Warnw(context.Background(), msg, r.kvs(fields)...)
}

func (r *rocketmqLogAdapter) Error(msg string, fields map[string]interface{}) {
	if r == nil || r.logger == nil {
		return
	}
	r.logger.Errorw(context.Background(), msg, r.kvs(fields)...)
}

func (r *rocketmqLogAdapter) Fatal(msg string, fields map[string]interface{}) {
	if r == nil || r.logger == nil {
		return
	}
	// glog 无 Fatalf 的非退出变体，用 Errorw 记录后不退出（Fatal 的「退出进程」副作用
	// 不应由日志桥接触发，否则官方库一次内部 Fatal 就会杀掉业务进程）。
	r.logger.Errorw(context.Background(), msg, append(r.kvs(fields), "mq.log.level", "fatal")...)
}

// Level 空实现：日志级别交给 glog 的配置控制，不响应 rlog 的级别设置。
func (r *rocketmqLogAdapter) Level(string) {}

// OutputPath 空实现：输出目标交给 glog，不支持 rlog 的单独输出路径设置。
func (r *rocketmqLogAdapter) OutputPath(string) error { return nil }

// discardRocketMQLogger 实现 rlog.Logger，丢弃所有日志（对应 nil 复位）。
type discardRocketMQLogger struct{}

func (discardRocketMQLogger) Debug(string, map[string]interface{})   {}
func (discardRocketMQLogger) Info(string, map[string]interface{})    {}
func (discardRocketMQLogger) Warning(string, map[string]interface{}) {}
func (discardRocketMQLogger) Error(string, map[string]interface{})   {}
func (discardRocketMQLogger) Fatal(string, map[string]interface{})   {}
func (discardRocketMQLogger) Level(string)                           {}
func (discardRocketMQLogger) OutputPath(string) error                { return nil }

// 编译期断言：适配器与官方包接口一致，避免上游升级后静默不匹配。
var (
	_ rlog.Logger = (*rocketmqLogAdapter)(nil)
	_ rlog.Logger = discardRocketMQLogger{}
)
