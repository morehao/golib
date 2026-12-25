package rabbitmq

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/mqaccess"
	amqp "github.com/rabbitmq/amqp091-go"
)

// SetBrokerInternalLog 把 RabbitMQ 官方客户端（amqp091）内部的诊断日志桥接到指定的 glog.Logger。
//
// 定位：mqaccess 自己打的「操作日志」由 Logger.Record 负责，而 amqp091 内部还会打
// 「库自身状态/报错」日志（协议错误、心跳超时……），默认被丢弃。本函数把这类内部日志
// 导进 glog，补上「库内部异常也不瞎」的盲区。
//
// 本函数放在 rabbitmq 子包（而非顶层 mqaccess），使只使用其他引擎的调用方不会被引入 amqp091。
//
// 语义与约束：
//   - 显式 opt-in：不调用本函数时 amqp091 保持默认行为（NullLogger，丢弃）。
//   - 进程级全局：amqp091.SetLogger 是进程级全局设置、非并发安全，必须在应用启动阶段
//     调用一次（勿在运行中反复切换）。
//   - 传 nil 表示「静默」：复位为 amqp091 默认的 NullLogger（丢弃）。
//   - 多次调用会覆盖前一次设置；内部使用互斥量串行化，避免并发写全局变量。
//
// 桥接进来的日志带 db.system=mq 与 mq.engine=rabbitmq 标签，与业务操作日志区分。
// amqp091 只有一个 Printf（无级别），统一按 Info 记录；文本内含 "error" 时升为 Warn
// （启发式，非精确级别）。
func SetBrokerInternalLog(logger glog.Logger) {
	brokerLogMu.Lock()
	defer brokerLogMu.Unlock()

	if logger == nil {
		amqp.SetLogger(amqp.NullLogger{})
		return
	}
	amqp.SetLogger(&amqpLogAdapter{logger: logger})
}

// brokerLogMu 串行化对 amqp091 全局 logger 的设置，避免并发写。
var brokerLogMu sync.Mutex

// amqpLogAdapter 把 amqp091 的内部 Printf 日志映射到 glog。
type amqpLogAdapter struct {
	logger glog.Logger
}

// Printf 实现 amqp091.Logging。amqp091 无日志级别，统一按 Info 记录；
// 文本内包含 "error" 时升为 Warn，尽量还原严重性（启发式，非精确级别）。
func (a *amqpLogAdapter) Printf(format string, v ...interface{}) {
	if a == nil || a.logger == nil {
		return
	}
	msg := fmt.Sprintf(format, v...)
	kvs := []any{mqaccess.KeyMqSystem, "mq", mqaccess.KeyMqEngine, "rabbitmq"}
	if strings.Contains(strings.ToLower(msg), "error") {
		a.logger.Warnw(context.Background(), msg, kvs...)
		return
	}
	a.logger.Infow(context.Background(), msg, kvs...)
}

// 编译期断言：本地适配器与官方包接口一致，避免上游升级后静默不匹配。
var _ amqp.Logging = (*amqpLogAdapter)(nil)
