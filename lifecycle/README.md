# lifecycle

基于标准库实现的应用生命周期管理与优雅退出库。

服务部署更新时，进程需要优雅退出：停止接收新请求、等待在途任务完成、释放外部资源。本模块提供统一的编排能力，替代裸 `http.ListenAndServe` 的硬关闭（会在退出时掐断正在处理的请求）。

## 特性

- **零第三方依赖**：仅使用 Go 标准库（与本仓 glog 记录日志）
- **多触发源**：系统信号（SIGTERM/SIGINT）、`Exit()` 主动触发、外部 context 取消、actor 出错即关
- **context 广播**：统一退出信号，后台任务 / 消费者 / 定时任务协作停止
- **HTTP 优雅收尾**：退出时用 `http.Server.Shutdown(ctx)` 等待在途请求完成
- **有序资源释放**：按阶段（先 HTTP 再依赖资源）执行收尾，同阶段并发执行
- **等待 actor 收尾**：退出时等待所有 actor 的 `run` 真正结束后再释放资源
- **可测试的退出入口**：`Run(ctx)` 返回 error，保留调用方 defer；`Wait()` 保持进程退出兼容性
- **异常传播**：actor error/panic、HTTP 启动失败和收尾超时返回非零退出码
- **退出超时兜底**：收尾超时强制退出，防止进程卡死
- **panic 可定位**：actor / cancel / closer 的 panic 日志携带调用栈

## 安装

```bash
import "github.com/morehao/golib/lifecycle"
```

## 快速开始

```go
package main

import (
	"context"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/lifecycle"
)

func main() {
	// 全局单例生命周期
	lc := lifecycle.Default()

	// 注册依赖资源收尾（按阶段顺序；收到信号后按 order 从早到晚执行）
	sqlDB, _ := db.DB() // *sql.DB
	lc.AddCloser(lifecycle.OrderStorage, sqlDB)

	// 注册后台任务 actor：run 出错会自动触发整体退出
	lc.AddActor("consumer", lifecycle.RecoverFunc(func(ctx context.Context) error {
		// 业务内监听 ctx.Done()，退出时正常返回
		return consumer.Run(ctx)
	}), func() { consumer.Stop() })

	// HTTP 服务（退出时优雅等待在途请求完成）
	r := gin.Default()
	srv := &http.Server{Addr: ":8080", Handler: r}
	lc.AddHTTPServer("http", srv)

	// 阻塞直到退出（信号 / Exit / actor 出错）；Run 返回错误时由调用方决定退出码。
	if err := lc.Run(context.Background()); err != nil {
		glog.Errorf(context.Background(), "lifecycle: %v", err)
		os.Exit(1)
	}
}
```

`AddHTTPServer` 将 HTTP 服务作为 actor 接入：监听失败或非生命周期触发的服务关闭会返回 error 并触发整体退出，不会只记录日志后让主流程继续阻塞。

如果需要在进程结束前执行调用方自己的 defer，请使用 `Run(ctx)` 并将清理逻辑放在 `main` 调用的函数内；需要注意，错误分支中的 `os.Exit(1)` 本身也不会执行 `main` 的 defer。

## 核心 API

| API | 说明 |
|-----|------|
| `Default()` | 返回全局单例生命周期实例 |
| `New()` | 创建独立生命周期实例 |
| `lc.Context()` | 广播退出信号的 context，后台任务监听其 `Done()`（外部不可取消） |
| `lc.Done()` | 退出通知 channel（触发退出后关闭） |
| `lc.AddCloser(stage, c)` / `lc.AddCloseFunc(stage, f)` | 注册有序收尾 |
| `lc.AddActor(name, run, cancel)` | 注册 actor，run 出错即触发整体退出 |
| `lc.AddHTTPServer(name, srv, opts...)` | 将 HTTP 服务作为 actor 接入，失败会触发整体退出 |
| `lc.Exit()` | 主动触发退出（同时关闭 `Done()` 并取消 `Context()`） |
| `lc.Run(ctx)` | 阻塞等待退出并编排收尾，返回异常原因；不调用 `os.Exit` |
| `lc.Wait()` | 阻塞等待退出并编排收尾，以 `os.Exit(0/1)` 结束进程 |
| `RunHTTPServer(srv, opts...)` | 启动 HTTP 服务并在退出时优雅关闭 |

### 退出语义与退出码

| 触发源 | `Run(ctx)` 返回值 | `Wait()` 进程退出码 |
|--------|------------------|--------------------|
| `Exit()`、SIGTERM/SIGINT、传入 `ctx` 取消 | `nil` | `0` |
| actor 返回非 nil error 或 panic（含 cancel panic） | 非 nil error | `1` |
| HTTP 启动失败、运行失败，或非生命周期触发的关闭 | 非 nil error | `1` |
| 退出总超时或 HTTP Shutdown 超时 | `ErrShutdownTimeout`（可用 `errors.Is` 判断） | `1` |

- 退出触发后，actor 因 `ctx.Done()` 协作停止而返回 `context.Canceled` 属于正常取消，不会把正常退出误报为异常。
- `Run` 不调用 `os.Exit`，调用方 defer 和后续清理可以执行；重复调用仅首次生效，后续直接返回 `nil`。
- `Wait` 直接调用 `os.Exit`，调用方 defer 不会执行；重复调用仅首次生效。

### 收尾阶段（stage）

`AddCloser` / `AddCloseFunc` 的 `stage` 数值越大越晚执行；同阶段内并发执行，不保证注册顺序。

| 常量 | 数值 | 用途 |
|------|------|------|
| `OrderServer` | 100 | HTTP 服务（最先关闭，停止接收新流量） |
| `OrderApp` | 200 | 应用层业务资源 |
| `OrderStorage` | 300 | DB / Redis / 分布式锁等依赖 |
| `OrderLog` | 400 | 日志 flush（最后） |

### 配置

| 方法 | 默认 | 说明 |
|------|------|------|
| `lc.SetTimeout(d)` | 15s | 退出总超时；`Wait` 超时后 `os.Exit(1)`，`Run` 返回 `ErrShutdownTimeout`；设为 `<=0` 表示不限时 |
| `lc.SetHTTPTimeout(d)` | 10s | HTTP 等待在途请求的宽限时间 |
| `lc.SetSignals(sigs...)` | SIGTERM, Interrupt | 监听的系统信号 |

> 注意：`Run` / `Wait` 启动后再 `AddActor` / `AddHTTPServer` / `AddCloser` 会被忽略并记录警告，应在启动前完成注册。

## HTTP 优雅收尾

裸 `http.ListenAndServe` 在进程退出时会立即关闭连接，掐断在途请求。`lifecycle` 用 `http.Server.Shutdown(ctx)` 等待在途请求在宽限时间内处理完毕后再关。

```go
srv := &http.Server{Addr: ":8080", Handler: router}

// 推荐：作为 actor 接入，失败会触发整体退出
lc.AddHTTPServer("http", srv)

// 兼容旧用法：仍可放在 goroutine 中，配合 lc.Run/lc.Wait；
// 服务异常同样会通知生命周期触发退出
go lifecycle.RunHTTPServer(srv, lifecycle.WithLifeCycle(lc))

// 需要预绑定端口或单独指定 HTTP 宽限时间时传入 option
lc.AddHTTPServer("http", srv, lifecycle.WithListener(ln), lifecycle.WithHTTPTimeout(5*time.Second))
```

`RunHTTPServer` 返回时 HTTP server 已确定关闭（Shutdown 完成或监听/运行出错）。退出编排会等待运行中的 `RunHTTPServer` 完成 Shutdown 后再继续，所以两种用法都保证先 Shutdown 再释放后续资源。

> 注意：不要再把同一个 `srv` 注册为 `OrderServer` 的 closer（`AddCloser`/`AddCloseFunc`），否则会与内部的 `Shutdown` 编排重复关闭。

### HTTP Shutdown 超时与资源释放边界

- 退出时使用 `HTTPTimeout` 作为 `Shutdown` 的宽限时间；宽限内完成的在途请求会正常返回。
- 超过宽限时间后，`RunHTTPServer` 会调用 `srv.Close()` 关闭监听器和连接，并返回 `ErrShutdownTimeout`（同时满足 `errors.Is(err, context.DeadlineExceeded)`）。
- Go 无法强制终止正在执行的 handler。若 handler 忽略 `r.Context()` 的取消信号，它在连接关闭后仍可能继续运行；handler 应监听 `r.Context().Done()` 并尽快返回。
- 一旦检测到收尾超时，生命周期会停止执行后续 stage 的 Closer，避免在仍可能运行的 handler 下释放 DB 等依赖资源造成 use-after-close。`Wait` 随后以退出码 1 强制结束进程；`Run` 返回错误，调用方应尽快结束进程，不要假设超时后 handler 已经停止。

## Actor 出错即关

后台任务作为 actor 注册，任一个 `run` 返回 error 或 panic 都会触发整体退出，避免后台 goroutine 静默失败。退出编排会并发调用所有 actor 的 `cancel`，并**等待每个 `run` 真正退出**（其 `ctx.Done()` 之后的清理逻辑会执行完毕），再由总超时兜底。

actor 的 `run` panic、`cancel` panic 以及 closer panic 都会记录调用栈；`cancel` panic 不会被静默吞掉，还会作为收尾异常返回（`Wait` 退出码为 1）。正常退出时 actor 返回 `context.Canceled` 属于协作停止，不会覆盖正常退出原因。

```go
lc.AddActor("job", lifecycle.RecoverFunc(func(ctx context.Context) error {
	return job.Run(ctx) // panic 也会被捕获并转为 error 触发退出
}), func() { job.Stop() })
```

> 提示：`AddActor` 内部已自动捕获 `run` 的 panic 并转为 error，`RecoverFunc` 是可选的显式包装。

## 部署侧配合

- 收尾开始时可以配合 readiness 探针摘除流量，再处理在途请求。
- 若需给网络层额外缓冲，可用 K8s `preStop` hook `sleep N` 后再发 SIGTERM；`SetTimeout` 应大于 `preStop sleep + HTTP 宽限` 之和。

## 设计文档

历史方案见 [docs/graceful-shutdown.md](../docs/graceful-shutdown.md)；当前 API 与退出语义以本 README 为准。
