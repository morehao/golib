# golib 简介
`golib` 是一个 golang 工具组件库，包含了一些个人在项目开发过程中总结的一些常用的工具函数和组件。

组件列表：
- [biz](#biz) 业务组件包
- [codegen](#codegen) 代码生成工具
- [gconc](#gconc) 并发任务池组件
- [gconstant](#gconstant) 业务常量（错误码与消息映射、日志字段 key）
- [gcache](#gcache) 统一 KV 缓存组件（memory / Redis 驱动）
- [gnotify](#gnotify) 通知组件（邮件 / 企业微信 / 短信 / 公众号）
- [gprompt](#gprompt) 可运营的提示词模板组件（版本化 + 变量校验）
- [gsetting](#gsetting) 配置管理组件
- [dbaccess](#dbaccess) 数据库客户端组件（支持 MySQL、Redis、Elasticsearch）
- [dict](#dict) 数据字典组件（类型 + 码值，支持树形层级）
- [distlock](#distlock) 分布式锁组件（不支持可重入）+ 主从选举
- [filestore](#filestore) 基于 `storage` 的文件业务层（元数据、去重、分片会话、预签名 URL）
- [gexcel](#gexcel) Excel 读写组件
- [gast](#gast) 语法树工具
- [gauth](#gauth) 鉴权组件（包含 jwtauth）
- [gcrypto](#gcrypto) 加解密组件
- [gerror](#gerror) 错误处理组件
- [glog](#glog) 日志组件
- [gllm](#gllm) LLM 接入配置层（config → eino model）
- [gtest](#gtest) 测试工具包（环境、独立库、HTTP/gin 辅助、存储一致性套件）
- [gtrace](#gtrace) OpenTelemetry Trace 初始化组件
- [gtree](#gtree) 树结构构建工具
- [gutil](#gutil) 常用工具函数集合（字符串/切片/时间/文件/网络/Shell/压缩/随机）
- [gvalidate](#gvalidate) 结构体校验组件（validator 封装、中文提示、字段级错误）
- [lifecycle](#lifecycle) 应用生命周期管理与优雅退出
- [task](#task) 任务调度组件
- [protocol](#protocol) 协议组件（包含 ghttp、gresty）
- [ratelimit](#ratelimit) 限流组件
- [storage](#storage) 统一对象存储组件（支持 S3、MinIO、OSS、COS、TOS）

# 安装
```bash
go get github.com/morehao/golib
```

# 内置表的建表与迁移（统一约定）

`gsetting`、`dict`、`filestore`、`task/gcron`、`task/gasync` 拥有自己的内置表，统一遵循同一套约定：

1. **默认建表**：创建实例（`New` / `Init` / `NewServer`）时自动执行幂等的 `AutoMigrate`，调用方零配置即可跑起来。
   注意 GORM 生成的 DDL 不含 `IF NOT EXISTS`，所以多副本在**空库上同时冷启动**时可能有一个副本首次启动失败
   （重启即恢复）。在意这一点就用 `WithoutAutoMigrate()` 关掉隐式建表，改由发布流程建表。
2. **需要自己掌控 DDL 时传 `WithoutAutoMigrate()`**：开关是构造选项（函数式选项模式），
   因此在共库、或运行时账号没有 DDL 权限的部署里，可以关掉隐式建表，改由发布流程用专用账号显式执行
   `dict.Migrate(db)` / `gsetting.Migrate(db)` / `filestore.Migrate(db)` / `gcron.AutoMigrate(db)` / `gasync.AutoMigrate(db)`。
   显式入口永远执行，不受开关影响。
3. **每个包的 README 都给出 MySQL 与 PostgreSQL 的完整 DDL**：由 `internal/ddlgen` 从 gorm tag 生成，
   并由测试逐语句校验，因此不会与实体漂移，可直接交给 DBA 手工执行。

> GORM 官方建议"生产环境用版本化迁移、别依赖 AutoMigrate"，那条建议针对的是**应用自己拥有的**表。
> 本库是拥有少量固定内置表的**可复用组件**，schema 由组件版本决定，因此选择"默认建表 + 显式退出选项"，
> 把"应用要不要碰 DDL"交给部署形态决定。同类先例是 `casbin-gorm-adapter` 的 `TurnOffAutoMigrate(db)`。

# 组件使用说明

## biz

### 简介
`biz` 是业务组件包，提供了业务开发中常用的基础设施组件。

### 子组件
- **gcontext**: 上下文工具，包含请求 ID、用户 ID、租户 ID 等上下文键值定义和格式化，以及显式的**租户作用域**（`CurrentScope`/`ExplicitScope`/`AllScope`）与唯一翻译点 `TenantScopeFilter`
- **gobject**: 通用业务对象，包含用户认证信息（UserClaims）、操作者信息（OperatorBaseInfo）、分页查询（PageQuery）
- **gconstant**: 业务常量定义，包含错误码（100000 系列）、API 版本等
- **gserver**: Gin 服务器相关。`RouterGroups` 是唯一的顶层路由分组工厂（路径 `/v1/{app}`），默认挂载 Trace 和访问日志，可用 `ginserver.WithoutAccessLog()` 单独关闭访问日志；业务模块通过 `Register(group, ...)` 注册路由。路由风格规范见 [docs/router-style.md](docs/router-style.md)
- **gmiddleware**: Gin 中间件，包含 JWT 认证、CORS、访问日志、Token 黑名单
- **gtest**: 可复用测试工具包（贴合 Go 主流）：环境来源、每用例独立库、HTTP/gin 助手、声明式 storage 契约套件。见 [gtest/README.md](gtest/README.md)

### 请求与任务上下文

入口校验请求 ID 后调用 `gincontext.SetRequestID` 同步 Gin 和标准上下文。非 Gin 入口可用 `gutil.WithRequestID`，供 glog 与 gtrace 读取。gasync Worker 的 ScopeInjector 只调用一次，Save 复用其上下文值并单独设置超时。Source 调用本地钩子时应传入从 Save 派生的上下文。

`mqaccess/nats.Config` 支持 PingInterval、DrainTimeout 和 MaxReconnects。后者为指针，nil 保留默认值，0 禁止重连，-1 无限重连。

### 特性
- 业务场景贴合，开箱即用
- 统一错误码规范
- 集成 JWT 认证和多租户支持

## codegen

### 简介
`codegen` 是一个代码生成工具，通过读取数据库表结构，支持生成基础的 CRUD 代码，包括 router、controller、service、dto、model、errorCode 等。生成的 router 层会注册 RESTful CRUD 路由（见 [docs/router-style.md](docs/router-style.md)）。

### 特性
- 支持 MySQL 数据库
- 支持 PostgreSQL 数据库
- 支持模板自定义和模板参数自定义
- 支持基于模板生成代码

### 使用
使用示例参照 [codegen 单测](codegen/gen_test.go)

## gconstant

### 简介
`gconstant` 定义跨服务共享的业务常量：按域分组的保留错误码区间及其消息映射（供 `gerror` 使用），以及日志层与中间件层共用的日志字段/Header/取值 key。

### 特性
- 错误码按域分组（DB / 系统 / 鉴权 / LLM，100000+），每组配套 `gerror.CodeMsgMap` 做码值到文案的映射
- 日志 key/常量（字段 key、Header、取值）供 `glog`、`biz/gmiddleware` 与业务代码复用
- 零外部依赖：只依赖 `gerror`，可在任意位置安全引入

## gcache

### 简介
`gcache` 是统一 KV 缓存抽象，提供可插拔的 `memory` / `redis` 驱动。

### 特性
- 接口 + 驱动注册（`Register` + 空导入，与 `storage`/`gllm` 一致）
- `GetOrLoad` 读穿透，进程内单飞；Redis 用 `SET NX PX` 短锁 + fail-open（不长时间阻塞）
- 值通过可插拔 `Codec`（默认 JSON）序列化；无全局单例
- `Config` 值对象 + 函数式 `Option`；新增能力加 `WithXxx`，不改 `New` 签名

### 使用
参见 [gcache README](gcache/README.md)。

## gnotify

### 简介
`gnotify` 是统一通知组件，采用渠道驱动注册。

### 特性
- 渠道：邮件（标准库 `net/smtp`）、企业微信群机器人 webhook、短信（阿里 / 腾讯）、公众号模板消息
- `Notifier` 接口 + 渠道注册表（`Register` + 空导入）；`Router` 显式指定渠道发送（不做隐式广播）
- 凭据由调用方注入（不隐式读 DB/env/settings）；零云 SDK（标准库 + 注入的 `http.Client`）
- 无持久化、无内部重试循环

### 使用
参见 [gnotify README](gnotify/README.md)。

## gprompt

### 简介
`gprompt` 提供可运营的提示词模板：按 code 标识、版本快照不可变、声明变量并做取值校验，并支持渲染。

### 特性
- 基于标准库 `text/template` 的纯函数渲染器（不引入 jinja/gonja）；存储为可插拔 `Source`（DB / 内存）
- 双向校验：模板引用 ↔ 声明变量，并做类型/范围/枚举/长度校验，给出字段级错误
- 不可变版本快照（`CurrentVersion` 指针）；自持表由 `internal/tablekit` 管理，DDL 由 `internal/ddlgen` 固定
- 不导入 `gllm`（只产出渲染后的文本）

### 使用
参见 [gprompt README](gprompt/README.md)。

## gconc

### 简介
`gconc` 是一个基于固定数量 worker 与有缓冲任务队列的统一并发任务池。

### 组件
提供单一 `*Pool` 类型，支持：
- 非阻塞 / 限时 / 阻塞任务提交
- 优雅与立即关闭
- 错误收集与回调
- panic 安全的 worker 池
- 运行时统计

### 特性
- 支持灵活的并发数控制
- 支持任务队列管理
- 支持优雅关闭和错误收集
- panic 安全的 worker 池
- 线程安全

### 使用
使用示例参照 [gconc 使用说明](gconc/README.md)

## gsetting

### 简介
`gsetting` 是配置管理组件，基于数据库的配置键值存储，支持多种数据类型和加密。

### 特性
- 支持 json/toml/yaml/string/int/bool/float 类型
- 支持加密存储
- 基于 GORM 封装

## dbaccess

### 简介
`dbaccess` 是数据库客户端组件集合，提供了多种数据库的封装和连接管理。

### 子组件
- **dbgorm**: MySQL/PostgreSQL/SQLite 数据库客户端，基于 GORM 封装
- **gormdao**: 泛型 DAO，封装基于泛型实体的基础增删改查、软删除过滤、事务绑定与通用查询条件（原名 `genericdao`）。`gormdao.WithoutErrorSnapshot()` 省略插入、更新失败时附加的数据快照，保留底层数据库错误，仍需单独控制 SQL 日志
- **gormplugin**: GORM 多租户插件：对 SELECT/UPDATE/DELETE 注入作用域条件，用三态 `Resolver`（未声明／全租户／按值）解析作用域，并支持 fail-closed 的 `MissingScope` 钩子
- **dbredis**: Redis 客户端，基于 go-redis 封装
- **dbes**: Elasticsearch 客户端，基于官方客户端封装

### 特性
- 统一的配置接口
- 集成日志记录
- 支持连接池配置
- 支持超时控制

### 使用
使用示例参照 [dbaccess 使用说明](dbaccess/README.md)

## dict

### 简介
`dict` 是通用数据字典组件：**类型 + 码值**两级模型，可选树形层级，支持类型级/项级 `extra` JSON。把散落在各服务的枚举收敛成可运营的数据，业务代码不再硬编码枚举。

### 特性
- 类型由**全表唯一**的 `code` 标识，类型表**不含任何分组/命名空间列**（与 RuoYi、yudao、JeecgBoot 一致）；共库即共享一个 `code` 命名空间，跨模块命名靠约定
- 项表用自然键 `type_code` 关联类型，并保留物化 `path` + `level`：整类型一次查询读全，内存组树
- 读取 fail-closed，错误可用 `errors.Is` 判别（`ErrTypeNotFound` / `ErrTypeDisabled` / `ErrItemNotFound` / `ErrItemDisabled`）
- `BatchExists` 一次查询校验最多 1000 个码值
- **不内置缓存**（每次读 DB），但保留 `Source` 接缝用于缓存装饰器
- 硬删（无 `deleted_at`）、唯一写入通道 `AdminAPI` 维护全部树不变量，并提供 `CheckIntegrity` 巡检
- 表按**多服务共库**设计：`dict.New` 默认自动建表（幂等），共库或运行时账号无 DDL 权限时传 `dict.WithoutAutoMigrate()` 关掉、改由发布流程显式 `dict.Migrate(db)`；`code` 全局唯一，接入前需确认命名不与他人冲突

### 使用
使用示例参照 [dict 使用说明](dict/README.md)

## distlock

### 简介
`distlock` 是基于 Redis 的分布式锁：恒开的自动续期、租约级锁丢失通知，以及构建在同一租约核心之上的**尽力而为（best-effort）主从选举**。另外提供进程内形态，供单副本部署使用。它是 **efficiency 锁**，不是 correctness 锁（不提供 fencing token）——确切的安全边界见 [distlock README](distlock/README.md)。

### 特性
- 后端由 `Config.Driver` 选择、driver 子包注册（`distlock/driver/redis`、`distlock/driver/memory`）；一个进程一种后端：`redis` 跨进程互斥，`memory` 进程内（单副本部署 / CLI / 本地开发，**不可**用于多副本）
- 核心包零后端依赖（只有 `google/uuid`）；`RedisConfig` 是纯数据，连接池由 redis driver 自建并由 `Close` 释放
- `Lease` 句柄：自动续期恒开；`Lost()` / `Context()` / `Cause()` 提供锁丢失通知
- 哨兵错误区分结果：竞争失败（`ErrLocked`）、锁丢失（`ErrLockLost` / `ErrRenewFailed`）、获取超时（`ErrAcquireTimeout`）、配置非法（`ErrInvalidConfig`）、后端未注册（`ErrDriverNotRegistered`）、已关闭（`ErrClosed`）、存储故障
- 慢失败的续期在确认窗口内继续重试（窗口至少容纳两次尝试），不会误杀健康租约；判定时刻不早于确认窗口，也不会被无限推迟
- 阻塞式 `Acquire`（指数退避 + full jitter）与非阻塞 `TryAcquire`；`Release` 幂等，且所有并发调用者拿到同一结果
- 可观测性：构造期一次性设置 `Hooks`（`OnAcquire` / `OnRenew` / `OnLost` / `OnRelease`，均带 `ctx`）
- **主从选举**复用同一租约核心：k8s 风格的 `OnStartedLeading` / `OnStoppedLeading` 回调，只有真丢失才让位

### 使用示例
```go
// import _ "github.com/morehao/golib/distlock/driver/redis"
locker, err := distlock.New(distlock.Config{
	Driver: distlock.DriverRedis, // 类型是 distlock.DriverType，常量拼错编译不过
	Redis:  &distlock.RedisConfig{Addr: "10.0.0.8:6379", Password: "***"},
}) // 进程内一个门面
if err != nil {
	// ErrInvalidConfig / ErrDriverNotRegistered / 连接失败。
	// 此时 locker 是 nil 接口，defer Close 只能放在这个检查之后。
	return err
}
defer locker.Close()
// 单副本部署：Driver 换成 distlock.DriverMemory，并 blank import distlock/driver/memory

lease, err := locker.TryAcquire(ctx, "order:pay:10086", 30*time.Second)
if errors.Is(err, distlock.ErrLocked) {
	// 被其他实例持有（正常竞争，不是错误）
	return
}
if err != nil {
	// 存储故障或配置非法
	return
}
defer lease.Release(context.Background()) // 走到这里 lease 必然非 nil

// 把「租约结束」接到工作 ctx 上：丢锁时自动中止临界区
workCtx, cancel := context.WithCancel(ctx)
defer cancel()
stop := context.AfterFunc(lease.Context(), cancel)
defer stop()
```

### 主从选举
```go
elector, err := distlock.NewLeaderElector(locker, distlock.LeaderConfig{
	Key: "svc:leader", // 必填，同集群一致
	TTL: 15 * time.Second,
})
err = elector.Run(ctx, distlock.Callbacks{
	OnStartedLeading: func(ctx context.Context) { runSingletonWork(ctx) },
	OnStoppedLeading: func(cause error) { /* nil：正常让位；非 nil：锁丢失 */ },
})
```

## filestore

### 简介
`filestore` 是 `storage`（S3 / 本地）之上的**文件业务层**：补齐落库元数据、全局内容去重、上传任务（分片 / 预签名直传）与预签名 URL 的签发/校验。`core_file_blob` 是全局共享的内容登记，`core_file` 是业务引用，`core_file_upload` 是上传任务。

### 特性
- 上传任务状态机：`uploading -> completing -> completed`，异常路径落 `aborted` / `expired` / `failed`
- 全局去重：同一存储域内所有应用共享同一份已登记内容；每次成功上传/复用产生独立 File
- 删除只软删除当前应用的 File，不回收物理对象
- 分片上传任务与预签名直传 / 下载的签发与校验
- 自持表：`New`/`Init` 默认建表（幂等），也可传 `WithoutAutoMigrate()` 改由发布流程 `filestore.Migrate(db)`
- MySQL 与 PostgreSQL 完整 DDL 见 [filestore README](filestore/README.md)

### 使用
参见 [filestore README](filestore/README.md)。

## gexcel

### 简介
`gexcel` 是基于 `excelize` 的简单封装，支持通过结构体便捷地读写 Excel 文件。

无论是读取 Excel 还是写入 Excel，都需要定义一个结构体，结构体的字段通过 tag（即 `ex`）来指定 Excel 的相关信息。

### 特性
- 通过结构体标签定义 Excel 列映射关系
- 支持读取和写入 Excel 文件
- 支持基于 validator 的数据验证

### 使用
使用示例参照 [gexcel 使用说明](gexcel/README.md)

## gast

### 简介
`gast` 是 Go 语言 AST 语法树操作工具，支持 AST 分析和代码生成。

### 特性
- 支持函数/方法查找
- 支持接口方法添加
- 支持常量添加
- 语法树遍历和操作

## gauth

### 简介
`gauth` 是鉴权组件，包含 JWT 认证能力。

### 子组件
- **jwtauth**: 泛型 JWT 签发解析，支持 HS256 算法，支持续签

### 特性
- 支持泛型 JWT 签发解析
- 支持 token 续签
- 支持 token 黑名单

### 使用
使用示例参照 [jwtauth 使用说明](gauth/jwtauth/README.md)

## gcrypto

### 简介
`gcrypto` 是加解密组件，提供常见的对称加密和非对称加密功能。

### 子组件
- **aes**: 支持 AES-128/192/256，GCM 模式（推荐）和 CBC 模式
- **rsa**: 支持加密、解密、签名、验证，PEM 格式密钥
- **bcrypt**: 密码哈希和校验

### 特性
- 支持环境变量配置密钥
- GCM 模式提供认证加密
- RSA 支持多种填充模式

### 使用
使用示例参照 [gcrypto 使用说明](gcrypto/README.md)

## gerror

### 简介
`gerror` 是错误处理组件，提供业务错误码封装，支持错误链和调用栈。

### 特性
- 支持 errors.Is/As
- 支持错误链包装
- 支持调用栈记录
- 业务错误码规范

## glog

### 简介
`glog` 是日志组件，对外提供统一的 `Logger` 接口、对内适配可插拔驱动（zap / log/slog），提供高性能结构化日志能力。

### 特性
- 双驱动：`zap`（默认）与 `log/slog`，共用一套 API 与配置
- 支持 Console/File 输出，文件按天分目录并按大小/份数/天数滚动
- 每个 file writer 支持 `_full`（全量）与 `_wf`（仅 warn 及以上）双文件
- 自动提取上下文字段：OTel 链路字段与自定义 `ExtraKeys`
- 支持结构化日志（`Infow`/`Warnw`/...）
- 支持脱敏 Hook：`WithFieldHookFunc`（字段）与 `WithMessageHookFunc`（消息）
- 高性能日志写入

### 使用
使用示例参照 [glog 使用说明](glog/README.md)

## gtrace

### 简介
`gtrace` 是 OpenTelemetry Trace 初始化组件，支持分布式链路追踪。

### 特性
- 支持 OTLP gRPC/HTTP 导出
- 支持 Exporter disable 机制
- 集成 zap 日志

### 使用
使用示例参照 [gtrace 使用说明](gtrace/README.md)

## gtree

### 简介
`gtree` 是树结构构建工具，通用的树形数据结构构建库，支持从节点列表构建树。

### 特性
- 提供 TreeNode 接口，只需实现 GetKey()、GetParentKey()、IsRoot() 方法
- 支持孤儿节点处理（忽略、提升为根节点、报错）
- 支持循环引用检测
- 支持节点排序（ID、Name、Order 或多级组合）
- 支持前序遍历和按层遍历

## gutil

### 简介
`gutil` 是常用工具函数集合，提供了开发过程中常用的工具函数。所有函数均无状态、只触达本机资源（内存、本地文件、本机 shell、本机网络探测），不依赖注入的配置/客户端，也不依赖外部服务。

### 子组件
- **random**: UUID(v7)、crypto 随机字节/hex/base64、数字串，以及**自定义字符集**的 `RandomFromSet(length, set)`（内置 `RandomCharset[Number|Alpha|Alphanumeric|Symbol]` 常量）
- **string**: 命名风格转换（snake/camel/Pascal）、截断、ID 大写化、去空白
- **time**: 格式化、请求耗时、按偏移取日/周/月/年区间
- **convert**: `any` 转 int64/uint64/float64/string、JSON 字符串
- **slice / copy**: 差集、去重、包含判断、分组、map 拷贝
- **file**: 扩展名处理、存在性判断、`CreateDir`、YAML 加载
- **net**: 本机 IP（`LocalIP`/`MustLocalIP`）、IPv4 与 uint32 互转、端口探测（`CheckPort`/`CheckPortTimeout`）
- **shell**: 执行本机 shell 命令并带回合并输出（`ExecShell`/`ExecShellContext`，支持 ctx 超时/取消）
- **zip**: 将目录或文件列表打包为 zip（`ZipDir`/`ZipFiles`），以及带目录穿越防护的解压（`Unzip`）

## task

### 简介
`task` 是任务调度组件包，包含定时任务与异步任务两个子包，均基于 GORM 持久化执行记录，并打通 glog 日志与 gtrace 链路追踪。

### 子组件
- **gcron**: 定时任务，基于 `robfig/cron/v3`，支持秒级 cron、多实例分布式锁互斥、执行记录落库
- **gasync**: 有状态任务中心：按类型注册 handler，任务可查状态 / 取消 / 重放，保留每次尝试记录，租约保证跨实例不重复执行；支持纯轮询 / 轮询+通知器两种唤醒形态与远程 HTTP Source

### 特性
- 秒级 cron 表达式与自定义时区
- 多实例分布式锁互斥（可自动续期；锁丢失会取消 handler 并记为 `lock_lost`）
- 任务级执行超时与同实例防重叠（gcron）
- 重试、超时、保留时长、优先级
- 执行记录自动落库（重启后重新注册幂等；重新注册**不覆盖**既有 `status`，运营侧 `Disable` 不会被重启抹掉）
- 可选内置崩溃兜底与执行记录保留策略（`StaleRunningCutoff` / `RunRetention`，默认关闭）
- 自动注入 TraceID、RequestID、RunID 与日志（字符串主键即任务/运行唯一标识）
- 跨进程 trace 传递
- gasync：执行期按 `LeaseTTL/3` 续租、停机用 `Release` 放租约，`manager.Start` 可启动维护循环（回收卡死任务 + 按 `Retention` 清理终态记录）

### 使用
使用示例参照 [task 使用说明](task/README.md)

## protocol

### 简介
`protocol` 是协议相关组件集合，提供了 HTTP 客户端的封装。

### 子组件
- **ghttp**: 增强的 HTTP 客户端，支持结构体映射、连接池、智能重试等功能
- **gresty**: 基于 Resty 的 HTTP 客户端封装，支持 SSE（Server-Sent Events）。`gresty.WithoutRequestBodyLog()` 和 `gresty.WithoutResponseBodyLog()` 分别关闭默认日志的请求体、响应体。默认记录 URL 与查询参数，使用 `gresty.WithoutURLLog()` 省略两者及 Resty 底层日志，调用方仍需保护返回的原始错误

### 特性
- 支持结构体自动映射
- 支持连接池优化
- 支持智能重试机制（4xx 不重试，5xx 重试）
- 支持 SSE 长连接
- 丰富的配置选项

### 使用
使用示例参照 [ghttp 使用说明](protocol/ghttp/README.md)

## storage

### 简介
`storage` 是统一对象存储组件，支持多家云厂商，提供一致的 API。

### 支持的厂商
- AWS S3
- MinIO
- 阿里云 OSS
- 腾讯云 COS
- 火山引擎 TOS
- 七牛云 Kodo

### 特性
- 跨厂商统一 API
- 分片上传（本地会话可续传，带 TTL 回收）
- 预签名 URL 生成（GET/PUT/PUT part；HMAC 签名令牌绑定 bucket/key/op）
- 对象列举（prefix/delimiter 与续传 token 分页）
- 批量操作（删除、拷贝）
- URI + PathBuilder 辅助，标准化资源标识与公网 URL
- 本地文件系统驱动，让业务服务自身充当对象存储

### 使用
参见 [storage README](storage/README.md)。

## ratelimit

### 简介
`ratelimit` 是限流组件，基于 Redis（redis_rate GCRA 算法）做分布式限流，Redis 故障时自动降级为本地令牌桶限流。

### 特性
- 支持 Redis 限流（go-redis-rate，GCRA 令牌桶）
- Redis 不可用时自动降级为进程内限流（fail-open），后台以指数退避探测，恢复后自动切回
- 降级/恢复事件可通过 `WithLogger` 输出日志
- `Close()` 释放后台 goroutine

### 注意
- 降级（fail-open）期间每个进程使用独立的本地限流器，多实例部署时聚合上限约为「实例数 × 配置值」，且各实例配额不共享
- `Rate`/`Burst`/`Period`/`CleanupInterval` 必须大于 0，否则 `NewLimiter` 返回错误
## gllm

### 简介
`gllm` 是 LLM 接入配置层：把配置值对象解析为 eino 的 `model.ToolCallingChatModel`。它负责「用哪个 provider、哪个模型、失败怎么办」，不负责「怎么和厂商协议通信」，后者由 eino-ext 组件完成。

### 特性
- 值对象配置，字段名固定（`providers` / `models` / `allow_degraded`），不依赖配置文件
- 调用方直接按模型名使用：`models` 的 key 就是模型名，不设中间层
- 启动期校验（`Resolve`）：配置错误在首次调用前暴露
- 显式可探测的降级：缺少 API Key 时回退到内置 fake 模型并置 `Model.Degraded = true`，而非启动失败
- 错误分类到保留码段（`120000-120099`）并附可重试矩阵
- 驱动注册表带能力声明；核心只依赖 eino，不依赖 eino-ext

### 支持的驱动
- `openai` —— OpenAI 及一切 OpenAI 兼容端点（DeepSeek、DashScope 兼容模式、Ark、vLLM、Ollama 等）；见 `gllm/driver/openai`
- `fake` —— 内置回退，自动注册

### 使用
参见 [gllm README](gllm/README.md)，分步接入指南见 [gllm 接入指南](docs/gllm-integration-guide.md)。

## gtest

### 简介
`gtest` 是贴合 Go 主流测试实践的轻量构件库。不是测试框架：不要求继承、不强制全局状态，语义仍是 `t.Run` / `t.Fatal` / `t.Cleanup`，断言请用 `testify` 或裸 `if`。

### 子组件
- **gtest**：环境来源（`LoadEnv` / `Source`）、默认 DSN 常量、`Golden`、`Eventually`、`CopyTree`、`Start`（应用装配）
- **gtest/dbtest**：每用例独立库（`New` + `Migrate` + `DropAll`）
- **gtest/httptest**：`NewContext(opts...)`、`NewRequest`/`Do`/`Decode`、`StartServer`（随机端口）
- **gtest/storagetest**：`FakeS3`、完整语义 `NewMem`、`StorageCases()` + `RunCases`、`PresignLiveCases()`

### 使用
参见 [gtest README](gtest/README.md)。

## gvalidate

### 简介
`gvalidate` 是结构体校验组件，封装 `go-playground/validator/v10`，带中文提示与字段级错误，让校验失败以可读的逐字段结果返回，而不是原始 validator 错误。

### 特性
- `Check(data any) error` —— 校验结构体，返回 `Errors`（`[]*FieldError`，含字段 + 文案）
- `Errors.First()` / `Errors.ToMap()` 与 `AsErrors(err)` 便于处理
- `RegisterValidation(tag, fn)` 注册自定义规则（线程安全，仅初始化一次）
- 内置中文翻译与懒加载单例初始化

## lifecycle

### 简介
`lifecycle` 是基于标准库实现的应用生命周期管理与优雅退出库（日志走 `glog`）。用于替代裸 `http.ListenAndServe` 的硬关闭（会在退出时掐断正在处理的请求）。

### 特性
- **零第三方依赖**：仅用标准库（另加 `glog` 记录日志）
- **多触发源**：系统信号（SIGTERM/SIGINT）、`Exit()` 主动触发、actor 出错即关
- **context 广播**：统一退出信号，后台任务 / 消费者 / 定时任务协作停止
- **HTTP 优雅收尾**：退出时用 `http.Server.Shutdown(ctx)` 等待在途请求完成
- **分阶段关闭**：`AddCloser`/`AddCloseFunc` 支持阶段顺序；`AddActor` 托管 goroutine
- `Default()`/`New()`/`SetInstance` 提供进程级生命周期实例

### 使用
参见 [lifecycle README](lifecycle/README.md)。
