# mqaccess

Go 消息队列访问层的统一「**操作日志封装**」。提供 NATS、RocketMQ、RabbitMQ、Redis Streams 四个引擎的便捷客户端，内置与
`dbaccess`（dbredis/dbgorm）一致的操作日志、trace/request_id 透传与连通性探测。

## 概述

`mqaccess` 采用「**顶层公共件 + 每引擎一子目录**」的形态（切法 A）：

- **顶层 `mqaccess`**：跨引擎真一致的部分——公共 Option（`WithLogConfig` / `WithCallerSkip`）、
  日志「**记录层**」（`Logger` / `Record`）、trace/request_id 透传的三步走约定（`InjectTrace` / `ExtractTrace`）。
- **`mqaccess/nats`**：NATS core 客户端（Publish/Subscribe），忠实暴露 NATS 语义。应用自管 Stream 时可选用 `mqaccess/nats/jetstream` 初始化连接，传输使用官方 SDK。
- **`mqaccess/rocketmq`**：RocketMQ 生产/消费者，忠实暴露 RocketMQ 语义（`SendResult` / `ConsumeResult`）。
- **`mqaccess/rabbitmq`**：RabbitMQ 客户端（基于 `amqp091-go`），忠实暴露 exchange/queue 声明、`Delivery.Ack/Nack`、prefetch、publisher confirm 语义。

- **`mqaccess/redisstream`**：复用 go-redis 客户端，记录 XADD 和 XREADGROUP，支持逐条恢复链路。

> **为什么不抽统一的 Producer/Consumer 接口？** gorm 的多引擎是借 `gorm.Dialector` 统一抽象、storage 是借
> S3 协议统一；消息队列**没有这种上游统一接口**。硬抽一个 `Producer/Consumer` 只会抽出「最小公约数」，
> 把 offset / ack 时机 / rebalance 等关键语义抹掉。所以每个引擎一子目录、各用各的 API，
> 共享的只有日志/配置/trace 这类真·跨引擎一致的薄片。详见设计文档 `docs` 与 §9/§10。

## 日志分层

- **记录层**（本包 `mqaccess.Logger`）：日志字段、callerSkip 校准、公共 Option——跨引擎一致。
  字段复用 `gconstant`：`db.operation`、`db.operation.content`、`app.request.duration_ms`、`app.response.code`、`server.address`。
- **埋点层**（各引擎子包）：在哪个点打、怎么拿成功/失败因引擎而异——NATS 包 `PublishMsg` 判 `err`；
  RocketMQ 用官方 `primitive.Interceptor` 拿 `SendResult` / `ConsumeResult`。各写各的。

## 快速开始（前置）

与 `glog` 一致：使用前必须 blank import 一个 log driver，并（可选）初始化全局 logger；
不初始化时各引擎的记录层会跟随全局配置或使用内置默认（console + debug + zap）。

```go
import (
    "github.com/morehao/golib/glog"
    _ "github.com/morehao/golib/glog/driver/zap" // 必须显式注册 log driver
)
```

---

## 1. NATS（`mqaccess/nats`）

#### 安装

```bash
import mqnats "github.com/morehao/golib/mqaccess/nats"
```

#### 配置说明

```go
type Config struct {
    Service        string        // 服务名（必填，落日志 service，也作为默认 NATS Name）
    URL            string        // nats://127.0.0.1:4222；可逗号分隔多个做故障转移
    Name           string        // 客户端名（可选，默认取 Service）
    ConnectTimeout time.Duration // 建连超时，<=0 用默认 5s
    User, Password string        // 基本认证（可选）
    Token          string        // Token 认证（可选）
    NKeySeedFile   string        // NKey 种子文件路径（可选；注意是文件路径，不是种子内容）
    TLSConfig      *tls.Config   // 自定义 TLS（可选）
}
```

#### 使用示例

```go
c, err := mqnats.New(&mqnats.Config{Service: "order-svc", URL: "nats://127.0.0.1:4222"})
if err != nil {
    panic(err)
}
defer c.Close()

// 订阅（回调 ctx 已带 trace/request_id）
sub, err := c.Subscribe("order.created", func(ctx context.Context, msg *nats.Msg) {
    // 此处 ctx 的 request_id / trace 已从消息 header 还原，业务日志自动串联
})
defer sub.Unsubscribe()

// 发布：必须带 header 时内部用 PublishMsg
// PublishWithTrace 会先把当前 ctx 的 traceparent + request_id 注入 header 再发。
if err := c.PublishWithTrace(ctx, "order.created", []byte(`{"id":1}`), map[string][]string{"X-Tenant": {"t1"}}); err != nil {
    panic(err)
}

// 仅验证连通
_ = c.HealthCheck(ctx)
```

> `HealthCheck` 要求 ctx 带 deadline；不传时本包会补默认超时。直接经 `Conn()` 调底层
> `FlushWithContext` 时没有这层兜底，需自行带 deadline。
>
> `Close` 是「排空后关闭」：先 `Drain` 并等待连接真正关闭（上限 30s，超时强制关闭并返回错误），
> 重复调用是幂等的。

#### JetStream 启动

应用负责创建或更新 Stream 时，可导入 `jsaccess "github.com/morehao/golib/mqaccess/nats/jetstream"` 和官方 `github.com/nats-io/nats.go/jetstream`。

```go
client, js, err := jsaccess.OpenStream(ctx, cfg, jetstream.StreamConfig{
    Name: "ORDERS", Subjects: []string{"orders.>"}, Storage: jetstream.FileStorage,
})
if err != nil {
    return err
}
defer client.Close()
_, err = js.Publish(ctx, "orders.created", data, jetstream.WithMsgID(eventID))
return err
```

`OpenStream` 调用官方 `CreateOrUpdateStream`，已有流也会更新，必须传完整配置。建连和排空使用 NATS 配置的超时，ctx 控制 Stream 操作。初始化失败关闭本次连接，成功后调用方负责关闭。若流由部署端预建或应用没有管理权限，使用 `jetstream.New(client.Conn())`。两种方式均由调用方控制 Consumer、PubAck、去重和消息确认，SDK 调用不自动注入 trace 或记录消息。仅导入 core NATS 不会引入此子包。

#### 自定义日志配置

```go
c, err := mqnats.New(cfg, mqaccess.WithLogConfig(customLogCfg))
// 业务在 mq 调用前又套了封装层时，可微调 caller：
c, err = mqnats.New(cfg, mqaccess.WithCallerSkip(5))
```

---

## 2. RocketMQ（`mqaccess/rocketmq`）

#### 安装

```bash
import "github.com/morehao/golib/mqaccess/rocketmq"
```

#### 配置说明

```go
type Config struct {
    Service        string        // 服务名（必填）
    NameServer     string        // NameServer 地址，必填（多个用 ";" 分隔）
    GroupName      string        // 生产/消费组名，必填
    AccessKey      string        // ACL（可选）
    SecretKey      string
    SecurityToken  string
    SendMsgTimeout time.Duration // 发送超时（可选）
    Retry          int           // 发送重试次数（可选，0 用客户端默认）
}
```

#### 使用示例

```go
// 生产者
p, err := rocketmq.NewProducer(&rocketmq.Config{
    Service: "order-svc", NameServer: "127.0.0.1:9876", GroupName: "order-producer",
})
if err != nil {
    panic(err)
}
defer p.Close()

// SendSyncWithTrace 会把当前 ctx 的 trace/request_id 注入消息 properties，再同步发送。
res, err := p.SendSyncWithTrace(ctx, "order-topic", []byte(`{"id":1}`))
fmt.Println(res.Status, res.MsgID) // SendResult 直接透出

// 消费者（回调返回值即 ack 语义：ConsumeSuccess / ConsumeRetryLater，原样透出不吞）
cons, err := rocketmq.NewConsumer(&rocketmq.Config{
    Service: "order-svc", NameServer: "127.0.0.1:9876", GroupName: "order-consumer",
}, "order-topic", func(ctx context.Context, msg *primitive.MessageExt) (consumer.ConsumeResult, error) {
    // ctx 的 trace/request_id 已从消息 properties 还原
    return consumer.ConsumeSuccess, nil
})
if err != nil {
    panic(err)
}
if err := cons.Start(); err != nil { // 非阻塞，内部拉取
    panic(err)
}
defer cons.Close()
```

#### 自定义日志配置

```go
p, err := rocketmq.NewProducer(cfg, mqaccess.WithLogConfig(customLogCfg), mqaccess.WithCallerSkip(5))
```

---

## 3. RabbitMQ（`mqaccess/rabbitmq`）

#### 安装

```bash
import "github.com/morehao/golib/mqaccess/rabbitmq"
```

#### 配置说明

```go
type Config struct {
    Service     string        // 服务名（必填）
    URL         string        // AMQP 连接串，优先使用；如 amqp://admin:admin123@127.0.0.1:5672/
    Host        string        // URL 为空时用下列字段拼 AMQP URI
    Port        int           // <=0 用 5672
    User, Password string     // AMQP 认证
    Vhost       string        // 虚拟主机，空用 "/"
    TLSConfig   *tls.Config   // 非空则 amqps + TLS
    DialTimeout time.Duration // 建连超时，<=0 用默认 5s
    Heartbeat   time.Duration // 心跳，<=0 用默认 10s
}
```

#### 使用示例

```go
c, err := rabbitmq.New(&rabbitmq.Config{Service: "order-svc", URL: "amqp://admin:admin123@127.0.0.1:5672/"})
if err != nil {
    panic(err)
}
defer c.Close()

// 声明（透传 amqp 语义；4.4 起 transient non-exclusive queue 默认禁用，用 durable 队列）
q, err := c.QueueDeclare("order.created", true, false, false, false, nil)
// 也可 c.ExchangeDeclare / c.QueueBind / c.Channel()

// 发布：PublishWithTrace 会先把 ctx 的 trace/request_id 注入 msg.Headers 再发，
// 内部走 publisher confirm，未获 broker 确认返回错误。exchange 传 "" 即默认 exchange，routingKey 用队列名。
err = c.PublishWithTrace(ctx, "", q.Name, amqp.Publishing{
    ContentType:  "application/json",
    DeliveryMode: amqp.Persistent,
    MessageId:    "msg-1",
    Body:         []byte(`{"id":1}`),
})

// 消费：独立 channel，手动 ack（AutoAck=false 默认）。ack 语义完全由 handler 掌握。
cons, err := rabbitmq.NewConsumer(c.Connection(), &rabbitmq.ConsumerConfig{
    Queue:    q.Name,
    Prefetch: 10,   // Qos 预取数；<=0 用 broker 默认
    AutoAck:  false, // 推荐手动确认
    // RequeueOnError: true, // handler 返回 error 时 Nack + requeue（默认 false，直接丢弃/进死信）
}, func(ctx context.Context, d amqp.Delivery) error {
    // 此处 ctx 的 request_id / trace 已从消息头还原，业务日志自动串联
    if err := handle(d.Body); err != nil {
        return err // 返回 error → 本层按 RequeueOnError 决定是否 Nack（handler 未自行 ack 时）
    }
    return d.Ack(false) // 成功自行 ack
}, mqaccess.WithCallerSkip(5))
if err != nil {
    panic(err)
}
if err := cons.Start(); err != nil { // 非阻塞，内部 goroutine 拉取
    panic(err)
}
defer cons.Shutdown()

// 仅验证连通
_ = c.HealthCheck(ctx)
```

> **ack 归属（透出不接管）**：`AutoAck=false`（默认）时本层不替调用方 ack，由 handler 自行 `d.Ack/Nack/Reject`。
> handler 返回 error 且未自行 ack 时，本层按 `RequeueOnError` 做一次 `d.Nack(false, requeue)`。
> 若 `AutoAck=true`，broker 一投递即视为成功，与 handler 结果无关，本层不会再调用 Ack/Nack。

#### 自定义日志配置

```go
c, err := rabbitmq.New(cfg, mqaccess.WithLogConfig(customLogCfg), mqaccess.WithCallerSkip(5))
```

---

## 4. Redis Streams（`mqaccess/redisstream`）

导入 `github.com/morehao/golib/mqaccess/redisstream` 和 `github.com/redis/go-redis/v9`。
传入已有的 `*redis.Client`（可来自 `dbredis.New`），由调用方负责关闭。
`New` 不发起网络请求，支持公共日志选项。阻塞读取时会占用连接，消费者较多时可单独建池。
若客户端已安装 dbredis 日志钩子，命令日志和 MQ 日志会分别记录，注意命令日志中的消息内容。

```go
mq, err := redisstream.New(rdb, &redisstream.Config{Service: "order-service"})
if err != nil { return err }
if err := mq.HealthCheck(ctx); err != nil { return err }

// 初始化时一次性建组，从最早保留的消息开始读。已有组可跳过这一步。
err = mq.Conn().XGroupCreateMkStream(ctx, "orders", "billing", "0").Err()
if err != nil && !redis.HasErrorPrefix(err, "BUSYGROUP") { return err }

_, err = mq.XAddWithTrace(ctx, &redis.XAddArgs{
    Stream: "orders", Values: map[string]any{"order_id": 123456},
})
if err != nil { return err }
```

普通 `XAdd` 原样转发 Values。`XAddWithTrace` 接受非空 `map[string]any`，复制后注入
`_mq.traceparent`、`_mq.tracestate` 和 `_mq.request_id`（按上下文提供的字段写入）。
业务键以 `_mq.` 开头时返回错误。使用按内容去重的 IDMPAUTO 时，链路字段也参与去重，需留意重试时的变化。

每个实例使用独立的 consumer 名称。下面读取一批消息，业务处理函数 `handle` 应保证幂等。
每条消息都从同一个父上下文恢复链路，成功后手动确认。

```go
process := func(msg redis.XMessage) error {
    msgCtx := redisstream.ExtractTrace(ctx, msg)
    if err := handle(msgCtx, msg); err != nil { return err }
    return mq.Conn().XAck(msgCtx, "orders", "billing", msg.ID).Err()
}
batch, err := mq.XReadGroup(ctx, &redis.XReadGroupArgs{
    Group: "billing", Consumer: consumer, Streams: []string{"orders", ">"},
    Count: 10, Block: 5 * time.Second,
})
if errors.Is(err, redis.Nil) { return nil } // 本轮无消息
if err != nil { return err }
for _, stream := range batch {
    for _, msg := range stream.Messages {
        if err := process(msg); err != nil { return err }
    }
}
```

`>` 只读取新消息。定期用原生 `XAutoClaim`（Redis 6.2+）接管超时未确认的消息，
即使某页为空也按游标继续。按业务最长处理时间设置 MinIdle，避免过早接管。

```go
for cursor := "0-0"; ; {
    msgs, next, err := mq.Conn().XAutoClaim(ctx, &redis.XAutoClaimArgs{
        Stream: "orders", Group: "billing", Consumer: consumer,
        MinIdle: 5 * time.Minute, Start: cursor, Count: 100,
    }).Result()
    if err != nil { return err }
    for _, msg := range msgs {
        if err := process(msg); err != nil { return err }
    }
    if next == "0-0" { break }
    cursor = next
}
```

确认不会删除 Stream 条目。按吞吐量和各消费组最大积压规划保留量，例如在 XAddArgs 中设置
`MaxLen: 100000, Approx: true`。裁剪可能删除尚未处理的消息，需监控消费滞后和 Pending。

## 自动日志记录

每次发布 / 消费都会打一条结构化日志（成功 `debug`，失败 `error`），落 `db.operation` 字段区分操作类型：

| 引擎 | 发布 op | 消费 op |
|---|---|---|
| NATS | `publish` | ——（core 无 ack，不记消费日志） |
| RocketMQ | `send` | `consume` |
| RabbitMQ | `publish` | `consume` |
| Redis Streams | `xadd` | `xreadgroup`（按批计时，含阻塞等待，空轮询跳过） |

caller 校准到业务调用行：NATS 为 2 帧、RocketMQ 同步发送为 4 帧（按各自链路校准，可用
`WithCallerSkip` 微调）。异步发送在回调里按**真实 broker 结果**记录；异步消费回调运行在引擎
goroutine 上，caller 指向运行时，无法落到业务行。
RabbitMQ 和 RocketMQ 消费侧 `app.request.duration_ms` 记录的是 **handler 处理耗时**（不是 broker RTT）。NATS core 为
至多一次投递、无 ack/nak 概念，消费日志无有效信息量，故**不记录**。典型字段：

```json
{"level":"debug","msg":"mq publish success","service":"order-svc","server.address":"nats://127.0.0.1:4222",
 "db.operation":"publish","app.request.duration_ms":0.04,"app.response.code":0,
 "db.operation.content":"order.created","trace.id":"...","span.id":"..."}
```

## 官方内部日志桥接（可选）

`mqaccess` 自己的「操作日志」由 `Logger.Record` 负责（上表）。除此之外，各官方客户端内部还会打
「库自身状态/报错」类日志（协议错误、心跳超时、rebalance、offset 异常……），默认被丢弃或打到标准输出。
需要把这类内部日志也导进 `glog` 时，启动阶段按所用引擎分别调用一次：

```go
// logger 为任意 glog.Logger；传 nil 表示静默（内部日志丢弃）。
rabbitmq.SetBrokerInternalLog(someGlogLogger)
rocketmq.SetBrokerInternalLog(someGlogLogger)
```

- **按引擎放在各自子包**：顶层 `mqaccess` 不再 import 任何官方客户端 SDK；只用 NATS 的调用方不会被
  带上 amqp091-go / rocketmq-client-go。哪个引擎需要桥接就调用哪个子包的入口（两个都用则调两次）。
- **显式 opt-in**：不调用时各官方库保持默认行为，`mqaccess` 不改变任何现有行为。
- **进程级全局、启动时调用一次**：底层是 `amqp091.SetLogger` / `rlog.SetLogger`，非并发安全，勿运行中反复切换。
- 桥接进来的日志带 `db.system=mq` 与 `mq.engine=<rabbitmq|rocketmq>` 标签，与业务操作日志区分。
- **NATS 不适用**：NATS 官方客户端没有内部 logger 接口，无可桥接内容。
- 级别映射：amqp091 只有 `Printf`（无级别）→ 统一 Info（含 "error" 升 Warn）；rocketmq 按其
  Debug/Info/Warning/Error/Fatal → glog 对应级别。

## 健康检查说明

- **Redis Streams**：`Client.HealthCheck(ctx)` 执行 PING。
- **NATS**：`Client.HealthCheck` 用 `FlushWithContext` 探测；ctx 无 deadline 时本包补默认超时。
- **RabbitMQ**：`Client.HealthCheck` 开一个临时 channel 探测；连接已关闭会直接报错。
- **RocketMQ**：本包**不提供** `HealthCheck`（避免臆造）。需要探测请用官方 `admin.NewAdmin` +
  `FetchAllTopicList` 自行实现。

## 引擎私有语义请直接用官方 SDK

`mqaccess` 只封装「连接/生命周期 + 操作日志 + trace 透传 + caller 校准」这一横切薄层。
以下引擎私有能力**不在本库封装**，请直接用官方客户端（本库均通过 `Conn()` / `Connection()` 等暴露底层对象）：

| 能力 | 官方入口 |
|---|---|
| NATS JetStream | `github.com/nats-io/nats.go/jetstream` |
| RocketMQ 延迟 / 顺序 / 消费过滤（TAG/SQL92） | `github.com/apache/rocketmq-client-go/v2`（`WithDelayTimeLevel` / `WithShardingKey` / `consumer.MessageSelector`） |
| RabbitMQ 断线重连 | 官方 `amqp091-go` 生态常规做法 |

## 上下文传递

- 生产端：`PublishWithTrace` / `SendSyncWithTrace` / `SendAsyncWithTrace` 会把 ctx 的
  `traceparent`/`tracestate` + `request_id` 写进消息（NATS header / RocketMQ properties / RabbitMQ `amqp.Table` headers）。
- 消费端：`Subscribe` / 消费回调会先还原 trace/request_id 到 ctx，业务日志（glog）自动带上 `trace.id`。
- carrier 的底层容器各引擎各不相同（NATS `map[string][]string`、RocketMQ `map[string]string`、
  RabbitMQ `map[string]interface{}`、Redis Streams 消息的 `_mq.*` 字段），trace 适配器各写各的；共享的是「注入→透传→还原 + InjectTraceFields」
  三步约定（顶层 `mqaccess/trace.go`）。
