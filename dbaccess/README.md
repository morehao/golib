# dbaccess

Go 数据库访问统一封装库，提供对多种数据库（GORM、Redis、Elasticsearch）的便捷访问接口。

## 概述

`dbaccess` 是一个数据库访问层的统一封装，集成了多种数据库客户端与 GORM 辅助组件：
- **dbgorm**: GORM 数据库客户端（支持 MySQL、PostgreSQL、SQLite），负责连接建立与配置
- **gormdao**: 通用 DAO，基于泛型实体封装基础增删改查、软删除过滤、事务绑定与通用查询条件（原名 `genericdao`）
- **gormplugin**: GORM 多租户插件，对 SELECT/UPDATE/DELETE 注入租户作用域条件
- **dbredis**: Redis 客户端
- **dbes**: Elasticsearch 客户端

> 三者关系：`dbgorm` 负责**连接**（拿到 `*gorm.DB`）；`gormdao` 在其上提供**通用 DAO**（泛型 CRUD，
> 通过 `DBGetter` 获取 `*gorm.DB`）；`gormplugin` 作为 GORM 插件挂到连接上实现**多租户隔离**，
> 与 gormdao 组合使用即可得到「租户隔离 + 通用 CRUD」的数据访问层。

所有客户端都内置了日志记录功能，与 `glog` 库无缝集成，自动记录数据库操作日志。

## 初始化方式

`glog` 存在两套并存的 logger：**全局默认 logger**（业务代码用包级函数打日志）与各包装层的**独立 logger**（负责 SQL/Redis/ES 日志）。两种方式互补，可同时使用。

### 方式一：项目初始化全局 glog（业务日志）

在程序入口用 `glog.InitLogger` 初始化全局 logger，业务代码直接用包级函数：

```go
import (
    _ "github.com/morehao/golib/glog/driver/zap" // 必须显式注册 driver！
    "github.com/morehao/golib/glog"
)

func main() {
    cfg := &glog.LogConfig{
        Service:    "myapp",
        Level:      glog.DebugLevel,
        Writers:    []glog.WriterConfig{{Type: glog.WriterConsole}},
        LoggerType: glog.LoggerTypeZap,
    }
    if err := glog.InitLogger(cfg); err != nil {
        panic(err)
    }
    defer glog.Close()

    glog.Infow(ctx, "hello", "k", "v") // 包级函数
}
```

### 方式二：包装层独立 logger（DB 日志）

`dbgorm`/`dbredis`/`dbes` 各自通过 `glog.NewLogger(cfg, glog.WithCallerSkip(n))` 创建独立 logger 实例。

- **不传 `WithLogConfig` 时**，默认配置跟随全局 logger（即方式一 `InitLogger` 的配置）；若未初始化过全局 logger，则使用内置默认配置（console + debug + zap）。
- **传入 `WithLogConfig(logCfg)` 时**，使用指定的独立配置。
- 日志 caller 默认已校准到业务调用 db 操作的那一行（`dbgorm=3`、`dbredis=4`、`dbes=6`）。若业务在 db 调用前又套了额外封装层，用各包的 `WithCallerSkip` 微调。

```go
db, err := dbgorm.New(&dbgorm.Config{DSN: "mysql://root:pwd@127.0.0.1:3306/demo"},
    dbgorm.WithLogConfig(customLogCfg), // 可选，默认跟随全局配置
)
```

> 注意：`LoggerType` 默认值为 `zap`，使用前必须 `import _ "github.com/morehao/golib/glog/driver/zap"`（或 `driver/slog`），否则会报 `unknown LoggerType`。

## 子模块

### 1. dbgorm - GORM 数据库客户端

支持 MySQL、PostgreSQL 与 SQLite 的 GORM ORM 封装，自动识别数据库类型和连接格式。

#### 安装

```bash
import "github.com/morehao/golib/dbaccess/dbgorm"
```

#### 配置说明

```go
type GormConfig struct {
    DSN             string        // 数据库连接 DSN（必须使用带 scheme 的 URI 格式，如 mysql://）
    Service         string        // 服务名（可选，默认从 DSN 解析数据库名）
    MaxSqlLen       int           // 日志最大 SQL 长度
    SlowThreshold   time.Duration // 慢 SQL 阈值
    MaxIdleConns    int           // 最大空闲连接数
    MaxOpenConns    int           // 最大打开连接数
    ConnMaxLifetime time.Duration // 连接最大存活时间
}
```

#### DSN 格式支持

支持的数据库连接 DSN 格式（必须是带 scheme 的 URI，driver 内部再归一化为各驱动的原生 DSN）：

**MySQL：**
```go
"mysql://user:password@host:port/database?charset=utf8mb4&parseTime=True&loc=Local"
```

**PostgreSQL：**
```go
"postgres://user:password@host:port/database?sslmode=disable"
// 或
"postgresql://user:password@host:port/database?sslmode=disable"
```

**SQLite：**
```go
"sqlite://:memory:"                  // 内存库，连接池内共享同一个库
"sqlite:///abs/path/app.db"          // 绝对路径
"sqlite://./data/app.db"             // 相对路径
"sqlite://data/app.db?mode=ro"       // 附带 SQLite URI 连接参数
"sqlite://data/app.db?_pragma=journal_mode(WAL)" // 推荐：直接写 PRAGMA 语句
```

SQLite 的 DSN 处理遵循以下约定：

- scheme 大小写不敏感，`sqlite://` 与 `SQLITE://` 等价。
- 引擎是**纯 Go 实现**（`github.com/ncruces/go-sqlite3`：SQLite 编译为 wasm 后翻译成 Go）。
  `CGO_ENABLED=0` 下可用，交叉编译不再需要 C 工具链，可产出全静态单二进制。
- 查询参数按 SQLite URI 参数解析，因此 `mode`、`cache`、`immutable`、`_pragma` 等都会真正生效。
  非内存库会被统一补上 `file:` 前缀——缺少该前缀时驱动会静默忽略 `mode`、`_txlock`、
  `_timefmt`、`_pragma`。
- 文件库默认注入 `_pragma=busy_timeout(5000)`，对齐旧引擎 `mattn/go-sqlite3` 隐式的 5000ms。
  该参数必须排在所有 PRAGMA 之前（驱动会把所有 `_pragma` 按顺序拼成一段脚本执行），
  因此总会被提到最前；自行传入 `busy_timeout` 时以传入值为准。
  > 注：ncruces/go-sqlite3 **v0.38 起**驱动已在执行任何 PRAGMA 前无条件设置默认 60s
  > busy timeout，本注入遂成为显式兜底（保留以兼容旧驱动，且显式优于隐式）。
- 文件库默认注入 `_txlock=immediate`（事务以 `BEGIN IMMEDIATE` 开始）。SQLite 默认的
  `BEGIN DEFERRED` 在读写锁升级时不会被 `busy_timeout` 重试，会直接报
  `database is locked`；如需改回，显式传入 `_txlock=deferred` 覆盖即可。
  > 注：v0.38 起驱动缺省 `txLock` 即为 `immediate`，本注入同样冗余但无害；且 **v0.38 起
  > 传入非法的 `_txlock` 值会在 `Open` 期直接报错**（旧版静默接受）。
- 内存库（`:memory:`）会被改写为 `file:/mem_<N>?vfs=memdb`。驱动编译时带
  `SQLITE_OMIT_SHARED_CACHE`（[SQLite 官方推荐](https://sqlite.org/compile.html#omit_shared_cache)），
  `cache=shared` 已经是空操作，共享内存库统一走官方
  [memdb VFS](https://github.com/ncruces/go-sqlite3/discussions/97)。
  **每次 `dbgorm.New` 都拿到一个独立的空库**（`dbgorm.New` 之外的直接 `gorm.Open` 同理）；
  需要跨连接池共享时，用命名内存库 `sqlite://file:memdb1?mode=memory`，同名即同库。
- 时间列使用驱动默认格式：写入 `2026-10-12T09:30:00.123456789Z`（RFC3339Nano），
  读取为 Auto，因此旧引擎写入的 `2026-10-12 09:30:00.123456789+00:00` 也能无损读回，
  纳秒与时区偏移都不丢；本包**不注入** `_timefmt`。显式传入 `_timefmt` 会同时收窄读格式，
  外部工具写入的其它格式将无法 `Scan` 回 `time.Time`。
- 旧引擎（`mattn/go-sqlite3`）专有的 URI 参数会被翻译为 `_pragma` 语句，不再被静默忽略：

  | 旧参数 | 翻译结果 |
  |---|---|
  | `_busy_timeout=8000` | `_pragma=busy_timeout(8000)` |
  | `_journal_mode=WAL` | `_pragma=journal_mode(WAL)` |
  | `_synchronous=FULL` | `_pragma=synchronous(FULL)` |
  | `_foreign_keys=1` | `_pragma=foreign_keys(1)` |
  | `_locking_mode=EXCLUSIVE` | `_pragma=locking_mode(EXCLUSIVE)` |

  其余旧参数（如 `_loc`）在新引擎下没有等价物，会被忽略；`cache=shared` 亦已失效。
- 日志中的 `database` 字段为文件路径，建议显式设置 `Config.Service` 以获得可读的服务名。

> **并发提示**：SQLite 是单写入者模型。文件库已通过 `_txlock=immediate` 规避锁升级失败；
> 内存库（memdb VFS）在并发事务下仍可能返回 `database table is locked`，此时请将
> `MaxOpenConns` 设为 `1`。需要更高读写并发时，可显式追加 `_journal_mode=WAL`
>（会翻译为 `_pragma=journal_mode(WAL)`）。

> **从 CGO 版本升级**：连接串无需改动，`sqlite://` 前缀、路径与查询参数语义保持一致，
> 落地数据的字节形状与错误文本有少量变化。详见
> [SQLite 去 CGO 迁移说明](../docs/sqlite-pure-go-migration.md)。

#### SQLite 时间列存储格式

| 写入方 | 落库字节（`hex()` 取值） | 纳秒 |
|---|---|---|
| 旧引擎 mattn | `2026-10-12 09:30:00.123456789+00:00` | 保留 |
| 本方言（默认） | `2026-10-12T09:30:00.123456789Z` | 保留 |

- 读取为驱动 Auto 模式，两种形状都能无损 `Scan` 回 `time.Time`，**纳秒与时区偏移都不丢**。
- 本包**不注入** `_timefmt`。可选值为 `sqlite`（写 `2026-10-12 09:30:00`，丢亚秒）、
  `rfc3339`、或自定义 layout；**显式传入会把读也收窄为同一格式**，此后外部工具写入的
  其它形状将无法 `Scan` 回 `time.Time`。
- 按时间列排序请用 `id`，或显式 `ORDER BY datetime(col)`；不要依赖两种形状的字典序混排。

#### SQLite 存量库升级提示（重要）

旧引擎写入的时间文本与新格式形状不同，**在混存库上**绑定 `time.Time` 的字符串比较会失配。
实测：cutoff = `2026-10-12 06:00:00Z` 时 `WHERE created_at < ?` 命中 **2 行**（正确 1 行），
即 cutoff **当天**的存量行会被判为早于 cutoff，保留/清理策略会出现静默多删。

检测 SQL（mattn 形状第 11 个字符是空格）：

```sql
SELECT count(*) FROM <表> WHERE substr(<时间列>, 11, 1) = ' ';
```

命中不为 0 时，请按下述之一处理（完整脚本见迁移文档）：

1. **首选**：用一次性 Go 程序把存量时间文本归一化为 RFC3339Nano
   （`SELECT id, col` → `time.Parse` → `UPDATE ... SET col = ?` 绑定 `time.Time`）；
2. **备选**：不改数据，改用 `_timefmt=2006-01-02 15:04:05.999999999-07:00`
   （与存量形状一致，代价是读取被收窄为单一 layout）。

> **不要**把共享查询里的 `created_at < ?` 改成 `datetime(created_at) < datetime(?)`：
> `task/gcron`、`task/gasync` 是多后端存储（MySQL/PostgreSQL/SQLite 共用同一段 SQL），
> `datetime()` 只在 SQLite 存在。

#### 驱动注册

dialector 通过 `init()` 自注册，**必须显式空导入**对应驱动包，否则 `dbgorm.New` 会报
`no registered dialector matches dsn`：

```go
import (
    _ "github.com/morehao/golib/dbaccess/dbgorm/driver/mysql"
    _ "github.com/morehao/golib/dbaccess/dbgorm/driver/postgres"
    _ "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
)
```

按需导入即可，只使用 SQLite 时无需引入 MySQL/PostgreSQL 驱动。

#### 本地集成测试

MySQL / PostgreSQL 驱动的集成测试需要真实服务端，连接串默认取 `gtest` 的约定值（与
`.env.example`、`docker-compose-dev` 一致），**默认值即可直接跑通**，无需额外配置：

| 后端 | 默认连接串 | 环境变量覆盖 |
|---|---|---|
| MySQL | `mysql://root:123456@127.0.0.1:3306/demo` | `MYSQL_URI` |
| PostgreSQL | `postgres://postgres:123456@127.0.0.1:5432/demo` | `POSTGRES_URI` |

起容器（`docker-compose-dev/mysql` 定义的 `mysql8`：端口 3306、root/123456；PostgreSQL 用 `postgres18`）：

```bash
# 默认值即对应这两个容器，直接跑：
go test ./dbaccess/dbgorm/...
# 连不上时测试会 Skip（而非 fail），需要真实覆盖请确保容器已启动、demo 库存在。
```

> 注意：集成测试在 `dbgorm.New` 失败时是 `t.Skip`，容器未起时「全绿」可能包含跳过，
> 需要真实覆盖时用 `-v` 查看 `--- PASS` 而非 `--- SKIP`。

#### 使用示例

```go
package main

import (
    "time"
    "github.com/morehao/golib/dbaccess/dbgorm"
    "github.com/morehao/golib/glog"
    _ "github.com/morehao/golib/glog/driver/zap" // 注册 zap driver，必须显式 import
    "gorm.io/gorm"
)

func main() {
    // 初始化日志
    logCfg := &glog.LogConfig{
        Service:   "app",
        Level:     glog.DebugLevel,
		Writers:   []glog.WriterConfig{{Type: glog.WriterConsole}},
        ExtraKeys: []string{glog.KeyAppRequestID},
    }
    defer glog.Close()
    glog.InitLogger(logCfg)

    // 创建数据库连接
    cfg := &dbgorm.GormConfig{
        DSN:             "mysql://root:123456@127.0.0.1:3306/demo?charset=utf8mb4&parseTime=True&loc=Local",
        Service:         "user-service",
        MaxSqlLen:       1000,
        SlowThreshold:   time.Second,
        MaxIdleConns:    10,
        MaxOpenConns:    100,
        ConnMaxLifetime: time.Hour,
    }

    db, err := dbgorm.New(cfg)
    if err != nil {
        panic(err)
    }
    defer db.DB().Close()

    // 使用 GORM 进行数据库操作
    var result int
    db.Raw("SELECT 1").Scan(&result)
}
```

#### 自定义日志配置

```go
customLogCfg := &glog.LogConfig{
    Service:   "custom-service",
    Level:     glog.DebugLevel,
    Writers:   []glog.WriterConfig{{Type: glog.WriterConsole}},
}

db, err := dbgorm.New(cfg, dbgorm.WithLogConfig(customLogCfg))
```

### 2. dbredis - Redis 客户端

Redis 客户端封装，集成了日志记录和连接验证。

#### 安装

```bash
import "github.com/morehao/golib/dbaccess/dbredis"
```

#### 配置说明

```go
type RedisConfig struct {
    Service      string        // 服务名（必填）
    Addr         string        // Redis 地址
    Password     string        // 密码
    DB           int           // 数据库编号
    DialTimeout  time.Duration // 连接超时
    ReadTimeout  time.Duration // 读取超时
    WriteTimeout time.Duration // 写入超时
}
```

#### 使用示例

```go
package main

import (
    "context"
    "time"
    "github.com/morehao/golib/dbaccess/dbredis"
    "github.com/morehao/golib/glog"
    _ "github.com/morehao/golib/glog/driver/zap" // 注册 zap driver，必须显式 import
)

func main() {
    // 初始化日志
    logCfg := &glog.LogConfig{
        Service:   "app",
        Level:     glog.DebugLevel,
		Writers:   []glog.WriterConfig{{Type: glog.WriterConsole}},
        ExtraKeys: []string{glog.KeyAppRequestID},
    }
    defer glog.Close()
    glog.InitLogger(logCfg)

    // 创建 Redis 客户端
    cfg := &dbredis.RedisConfig{
        Service:      "cache-service",
        Addr:         "127.0.0.1:6379",
        Password:     "",
        DB:           0,
        DialTimeout:  5 * time.Second,
        ReadTimeout:  3 * time.Second,
        WriteTimeout: 3 * time.Second,
    }

    client, err := dbredis.New(cfg)
    if err != nil {
        panic(err)
    }
    defer client.Close()

    // 使用 Redis 客户端
    ctx := context.WithValue(context.Background(), "requestId", "12345")
    
    // 设置值
    err = client.Set(ctx, "key", "value", 0).Err()
    
    // 获取值
    val, err := client.Get(ctx, "key").Result()
}
```

#### 自定义日志配置

```go
customLogCfg := &glog.LogConfig{
    Service:   "custom-redis",
    Level:     glog.InfoLevel,
}

client, err := dbredis.New(cfg, dbredis.WithLogConfig(customLogCfg))
```

### 3. dbes - Elasticsearch 客户端

Elasticsearch 客户端封装（基于官方 `go-elasticsearch` **v9**），提供简单客户端和类型安全客户端，内置统一日志/耗时/caller 追踪。

> **查询 DSL 统一使用官方 `esdsl` 包**（`github.com/elastic/go-elasticsearch/v9/typedapi/esdsl`）。
> 官方 builder 是编译期类型安全的、由 ES specification 自动生成、覆盖全部查询/聚合/mapping/sort 类型。
> 早期自研的 `Builder`/`BuildMap`/`BuildSortField` 已移除，请迁移到 `esdsl` 或 typed API。

#### 安装

```bash
import "github.com/morehao/golib/dbaccess/dbes"
```

#### 配置说明

```go
type ESConfig struct {
    Service  string // 服务名称
    Addr     string // ES 地址
    User     string // 用户名
    Password string // 密码
}
```

#### 使用示例

**基本使用：**

```go
package main

import (
    "context"
    "strings"
    "github.com/morehao/golib/dbaccess/dbes"
    "github.com/morehao/golib/glog"
    _ "github.com/morehao/golib/glog/driver/zap" // 注册 zap driver，必须显式 import
)

func main() {
    // 初始化日志
    logCfg := &glog.LogConfig{
        Service:   "app",
        Level:     glog.DebugLevel,
		Writers:   []glog.WriterConfig{{Type: glog.WriterConsole}},
        ExtraKeys: []string{glog.KeyAppRequestID},
    }
    defer glog.Close()
    glog.InitLogger(logCfg)

    // 创建 ES 客户端
    cfg := &dbes.ESConfig{
        Service:  "search-service",
        Addr:     "http://localhost:9200",
        User:     "",
        Password: "",
    }

    simpleClient, typedClient, err := dbes.New(cfg)
    if err != nil {
        panic(err)
    }

    ctx := context.WithValue(context.Background(), "requestId", "12345")

    // 使用类型安全客户端
    res, err := typedClient.Search().
        Index("accounts").
        Query(&types.Query{
            MatchAll: types.NewMatchAllQuery(),
        }).Do(ctx)
}
```

**使用 esdsl 构建查询（推荐）：**

官方 `esdsl` 提供链式、类型安全的 DSL 构造器，直接传给 typed client，无需手写 map 或手动 JSON 序列化：

```go
import (
    "context"

    "github.com/elastic/go-elasticsearch/v9/typedapi/esdsl"
    "github.com/elastic/go-elasticsearch/v9/typedapi/types"
    "github.com/elastic/go-elasticsearch/v9/typedapi/types/enums/sortorder"
)

func ptr[T any](v T) *T { return &v }

func search(ctx context.Context, typedClient *elasticsearch.TypedClient) error {
    res, err := typedClient.Search().
        Index("accounts").
        Size(20).
        From(10).
        Source_(esdsl.NewSourceConfig().
            SourceFilter(esdsl.NewSourceFilter().Includes("firstname", "lastname", "email"))).
        Query(esdsl.NewMatchQuery("firstname", "Amber")).
        AddAggregation("avg_balance", esdsl.NewAverageAggregation().Field("balance")).
        Sort(
            esdsl.NewSortOptions().
                AddSortOption("balance", esdsl.NewFieldSort(sortorder.Desc)).
                AddSortOption("_score", esdsl.NewFieldSort(sortorder.Asc)),
        ).
        Highlight(esdsl.NewHighlight().
            Fields([]map[string]types.HighlightField{
                {"address": {FragmentSize: ptr(200), NumberOfFragments: ptr(3)}},
            })).
        Do(ctx)
    if err != nil {
        return err
    }
    _ = res
    return nil
}
```

生成的 DSL（与手写等价，但编译期校验字段名、枚举、嵌套层级）：

```json
{"aggregations":{"avg_balance":{"avg":{"field":"balance"}}},"from":10,
 "highlight":{"fields":[{"address":{"fragment_size":200,"number_of_fragments":3}}]},
 "query":{"match":{"firstname":{"query":"Amber"}}},"size":20,
 "sort":[{"_score":{"order":"asc"},"balance":{"order":"desc"}}],
 "_source":{"includes":["firstname","lastname","email"]}}
```

**底层 JSON 逃生口（少数场景）：**

复杂布尔查询等结构首选 `esdsl`；若确需完全手控 JSON，用 typed API 的 `Raw(...)` 或简单客户端的 `Search.WithBody(strings.NewReader(...))`。

#### 常见 esdsl 构造器

- 查询：`esdsl.NewMatchQuery`、`NewTermQuery`、`NewNumberRangeQuery(...).Gte/Lt`、`NewBoolQuery().Must/Filter/Should/MustNot`、`NewMatchAllQuery`
- 聚合：`esdsl.NewTermsAggregation().Field().Size()`、`NewAverageAggregation()`、`NewSumAggregation()`、`NewDateHistogramAggregation()`
- 排序：`esdsl.NewSortOptions().AddSortOption(field, esdsl.NewFieldSort(order))`
- 高亮：`esdsl.NewHighlight().Fields(...)`
- 字段映射：`esdsl.NewTypeMapping().AddProperty(name, esdsl.NewTextProperty())` 等

> 完整列表见 [官方 esdsl 文档](https://www.elastic.co/docs/reference/elasticsearch/clients/go/typed-api/esdsl)。

#### 自定义日志配置

```go
customLogCfg := &glog.LogConfig{
    Service:   "custom-es",
    Level:     glog.InfoLevel,
}

simpleClient, typedClient, err := dbes.New(cfg, dbes.WithLogConfig(customLogCfg))
```

### 4. gormdao - 通用 DAO

基于泛型实体的通用 DAO 封装（原名 `genericdao`），在 `dbgorm` 建立的 `*gorm.DB` 之上提供基础增删改查，
并内置软删除过滤、事务绑定与通用查询条件。

```bash
import "github.com/morehao/golib/dbaccess/gormdao"
```

- 泛型签名 `NewDao[Entity, List, ID](tableName, daoName, getDB, opts...)`；`getDB` 是返回 `*gorm.DB` 的 `DBGetter`，因此可对接 `dbgorm` 的连接。
- 表名/列名统一交给 GORM Dialector 按方言引用，保留字表名（`user`、`order` 等）开箱可用。
- 通过 `WithTx(tx)` 复用当前事务；软删除默认过滤，`IncludeDeleted()` 可关闭。
- 完整说明见包文档 `gormdao/doc.go`。

### 5. gormplugin - GORM 多租户插件

GORM 多租户插件，在 Query、Update、Delete 回调前自动注入租户过滤条件（如 `table.tenant_id = ?`），实现数据访问的租户隔离。

```bash
import "github.com/morehao/golib/dbaccess/gormplugin"
```

- 字段名由调用方通过 `ScopeConfig.FieldName` 必填指定（如 `tenant_id`、`company_id`），无隐含默认值。
- 三态作用域解析：`Resolver` 区分「未声明作用域」「已声明但不过滤（全租户）」「按值过滤」。
- 缺失作用域可 fail-closed：`MissingScope` 钩子在 context 未声明作用域时回调，返回 error 即不执行本次 SQL。
- 支持 `SkipTables`（表级跳过）与 `Skip`（单次操作跳过）。
- 完整说明见 [gormplugin/README.md](gormplugin/README.md)。

## 特性

### 自动日志记录

所有数据库客户端都内置了日志记录功能，自动记录：
- SQL 查询
- Redis 命令
- Elasticsearch 请求
- 慢查询/慢命令
- 错误信息

### DSN 格式要求

`dbgorm` 仅支持带 scheme 的 URI 格式连接串（配置字段为 `DSN`，yaml key 为 `dsn`）：
- MySQL：必须以 `mysql://` 开头
- PostgreSQL：必须以 `postgres://` 或 `postgresql://` 开头
- SQLite：必须以 `sqlite://` 开头（大小写不敏感）

### 上下文传递

支持通过 `context.Context` 传递请求 ID 等额外信息，便于日志追踪：

```go
ctx := context.WithValue(context.Background(), "requestId", "12345")
db.WithContext(ctx).Find(&users)
client.Get(ctx, "key")
```

## 最佳实践

1. **连接池配置**：根据应用场景合理配置连接池参数
2. **超时设置**：为数据库操作设置合理的超时时间
3. **慢查询日志**：配置 `SlowThreshold` 记录慢查询
4. **日志级别**：根据环境配置适当的日志级别
5. **资源释放**：使用 `defer` 确保连接正确关闭

## 依赖

- `gorm.io/gorm` - GORM ORM
- `gorm.io/driver/mysql` - MySQL 驱动
- `gorm.io/driver/postgres` - PostgreSQL 驱动
- `github.com/ncruces/go-sqlite3` + `.../gormlite` - SQLite 驱动（纯 Go，间接依赖 `go-sqlite3-wasm/v6`、`julianday`）
- `github.com/redis/go-redis/v9` - Redis 客户端
- `github.com/elastic/go-elasticsearch/v9` - Elasticsearch 官方客户端（含 typed API 与 esdsl DSL 构造器）
- `github.com/morehao/golib/glog` - 日志库

> **SQLite 与 CGO**：本方言为**纯 Go 实现**（SQLite 编译为 wasm 后翻译成 Go），
> `CGO_ENABLED=0` 可直接编译与运行，交叉编译不需要 C 工具链。
> 代价是二进制体积：引用本方言的最小程序实测由 11,875,186 B 增至 23,400,978 B
> （**+10.99 MiB**，阈值 ≤12 MiB），冷编译耗时由 61.23 s 降至 29.25 s（约 −52%）。
> 需要 SQLCipher/加密扩展时本方言不支持，须另行评估。
