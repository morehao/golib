# golib

`golib` is a golang utility library containing common tool functions and components summarized from personal project development experience.

Components:
- [biz](#biz) Business components
- [codegen](#codegen) Code generation tools
- [gcache](#gcache) Unified KV cache component (memory / Redis drivers)
- [gconc](#gconc) Concurrent task pool component
- [gconstant](#gconstant) Business constants (error codes + message maps, log keys)
- [gnotify](#gnotify) Notification component (email / WeCom / SMS / WeChat MP)
- [gprompt](#gprompt) Operable prompt template component (versioning + variable validation)
- [gsetting](#gsetting) Configuration management component
- [dbaccess](#dbaccess) Database client components (supports MySQL, Redis, Elasticsearch)
- [dict](#dict) Data dictionary component (type + code value, tree hierarchy)
- [distlock](#distlock) Distributed lock component (non-reentrant) + leader election
- [filestore](#filestore) File business layer on top of `storage` (metadata, dedup, multipart sessions, presigned URLs)
- [gexcel](#gexcel) Excel read/write component
- [gast](#gast) AST syntax tree tool
- [gauth](#gauth) Authentication component (includes jwtauth)
- [gcrypto](#gcrypto) Encryption/decryption component
- [gerror](#gerror) Error handling component
- [glog](#glog) Logging component
- [gllm](#gllm) LLM access configuration layer (config → eino model)
- [gtest](#gtest) Testing toolkit (env, isolated DB, HTTP/gin helpers, storage conformance)
- [gtrace](#gtrace) OpenTelemetry Trace initialization component
- [gtree](#gtree) Tree structure construction tool
- [gutil](#gutil) Common utility functions collection (string/slice/time/file/net/shell/zip/random)
- [gvalidate](#gvalidate) Struct validation component (validator wrapper, zh-CN messages, field errors)
- [lifecycle](#lifecycle) Application lifecycle management and graceful shutdown
- [task](#task) Task scheduling components
- [protocol](#protocol) Protocol components (includes ghttp, gresty)
- [ratelimit](#ratelimit) Rate limiting component
- [storage](#storage) Unified object storage component (supports S3, MinIO, OSS, COS, TOS)

# Installation
```bash
go get github.com/morehao/golib
```

## Running Tests

Some tests require real database connections (MySQL, PostgreSQL, Redis, Elasticsearch). To avoid hardcoding credentials in test code, copy `.env.example` to `.env` and configure your local connection settings:

```bash
cp .env.example .env
# edit .env with your local credentials

# Run all tests (auto-loads .env via env_test.go)
go test ./...

# Run sub-package tests (inject env manually)
source .env && go test ./codegen/...
```

## Built-in tables: migration convention

`gsetting`, `dict`, `filestore`, `task/gcron`, `task/gasync` and `task/gasync` (`core_job` / `core_job_run`) own their own tables and follow one shared convention:

1. **Migrate by default.** Constructors (`New` / `Init` / `NewServer`) run an idempotent `AutoMigrate`, so a caller
   needs no extra step. Note that GORM's generated DDL has no `IF NOT EXISTS`, so replicas starting cold at the
   same time can race and one of them may fail its first boot — use `WithoutAutoMigrate()` if that matters
   (or run the DDL from the release pipeline).
2. **`WithoutAutoMigrate()` when you own the DDL.** The switch is a constructor option (functional options),
   so a shared database — or a runtime account without DDL privileges — can turn the implicit migration
   off and let the release pipeline run `dict.Migrate(db)` / `gsetting.Migrate(db)` / `filestore.Migrate(db)` /
   `gcron.AutoMigrate(db)` / `gasync.AutoMigrate(db)` / `gasync.AutoMigrate(db)` with a dedicated account. The explicit
   entry always runs, regardless of the switch.
3. **Every package README ships complete MySQL and PostgreSQL DDL**, generated from the gorm tags by
   `internal/ddlgen` and asserted statement-by-statement in tests, so it cannot drift from the models.

> GORM's own advice is "use versioned migrations in production, don't rely on AutoMigrate". That advice targets
> tables **an application owns**. This library is a **reusable component** owning a few fixed tables whose schema
> is determined by the component version, so it chooses "migrate by default + an opt-out option" and leaves the
> "should the app touch DDL" decision to the deployment. The precedent is `casbin-gorm-adapter`'s
> `TurnOffAutoMigrate(db)`.

The `.env` file is gitignored and will not be committed. If no environment variables are set, tests fall back to default values (`127.0.0.1` with password `123456`), so CI pipelines work without any extra setup.

For VS Code, configure `.vscode/settings.json` to inject environment variables:

```json
{
  "go.testEnvVars": {
    "MYSQL_DSN": "root:123456@tcp(127.0.0.1:3306)/demo?charset=utf8mb4&parseTime=True",
    "REDIS_ADDR": "127.0.0.1:6379",
    "REDIS_PASSWORD": "123456"
  }
}
```

Test-specific environment variables:

| Variable | Description | Default |
|---|---|---|
| `MYSQL_DSN` | MySQL DSN for codegen tests | `root:123456@tcp(127.0.0.1:3306)/demo?...` |
| `POSTGRES_DSN` | PostgreSQL DSN for codegen tests | `host=127.0.0.1 user=postgres password=123456...` |
| `REDIS_ADDR` | Redis address | `127.0.0.1:6379` |
| `REDIS_PASSWORD` | Redis password | `123456` |
| `ELASTICSEARCH_ADDR` | Elasticsearch address | `http://localhost:9200` |

# Components

## biz

### Overview
`biz` is a business component package providing commonly used infrastructure components for business development.

### Sub-components
- **gcontext**: Context utilities: request ID, user ID, tenant ID and other context key-value definitions, formatting, plus explicit **tenant scope** (`CurrentScope`/`ExplicitScope`/`AllScope`) with `TenantScopeFilter` as the single translator to data-layer filtering
- **gobject**: Common business objects, including user authentication info (UserClaims), operator info (OperatorBaseInfo), pagination query (PageQuery)
- **gconstant**: Business constant definitions, including error codes (100000 series), API versions, etc.
- **gserver**: Gin server related. `RouterGroups` is the unique top-level route group factory (path `/v1/{app}`), auto-mounting otelgin & access-log middleware; business modules register routes via `Register(group, ...)`. Routing style spec: [docs/router-style.md](docs/router-style.md)
- **gmiddleware**: Gin middleware, including JWT authentication, CORS, access logging, Token blacklist
- **gtest**: Reusable testing toolkit (idiomatic Go): env source, per-test isolated DB, HTTP/gin helpers, and a declaration-based storage conformance suite. See [gtest/README.md](gtest/README.md)

### Features
- Business scenario-oriented, ready to use
- Unified error code specification
- Integrated JWT authentication and multi-tenant support

## codegen

### Overview
`codegen` is a code generation tool that reads database table structures and supports generating basic CRUD code, including router, controller, service, dto, model, errorCode, etc. The generated router layer registers RESTful CRUD routes (see [docs/router-style.md](docs/router-style.md)).

### Features
- Supports MySQL database
- Supports PostgreSQL database
- Supports template customization and template parameter customization
- Supports code generation based on templates

### Usage
For usage examples, refer to [codegen unit tests](codegen/gen_test.go)

## gconstant

### Overview
`gconstant` defines shared business constants used across services: reserved error-code ranges paired with their message maps (consumed by `gerror`), and logging field/header/value keys used by the logging and middleware layers.

### Features
- Error-code ranges grouped by domain (DB / system / auth / LLM, 100000+), each with a `gerror.CodeMsgMap` for code → message translation
- Log keys/constants (field keys, headers, values) shared by `glog`, `biz/gmiddleware`, and business code
- Dependency-free: only depends on `gerror`, so it is safe to import anywhere

## gcache

### Overview
`gcache` is a unified KV cache abstraction with pluggable `memory` / `redis` drivers.

### Features
- Interface + driver registration (`Register` + blank import, consistent with `storage`/`gllm`)
- `GetOrLoad` read-through with in-process single-flight; Redis uses `SET NX PX` short-lock + fail-open (never blocks long)
- Values serialized via pluggable `Codec` (default JSON); no global singleton
- `Config` value object + functional `Option`s; new capabilities add `WithXxx` without changing `New`

### Usage
See [gcache README](gcache/README.md).

## gnotify

### Overview
`gnotify` is a unified notification component with channel-driver registration.

### Features
- Channels: email (stdlib `net/smtp`), WeCom group-robot webhook, SMS (Aliyun / Tencent), WeChat MP template message
- `Notifier` interface + channel registry (`Register` + blank import); `Router` sends to an explicit channel (no implicit broadcast)
- Credentials injected by caller (no implicit DB/env/settings read); zero cloud-SDK (stdlib + injected `http.Client`)
- No persistence, no internal retry loop

### Usage
See [gnotify README](gnotify/README.md).

## gprompt

### Overview
`gprompt` provides operable prompt templates: code-identified prompts, immutable version snapshots, declared variables with value validation, and rendering.

### Features
- Pure-function renderer on stdlib `text/template` (no jinja/gonja); storage is a pluggable `Source` (DB / memory)
- Two-way validation: template refs ↔ declared variables, plus type / range / enum / length checks with field-level errors
- Immutable version snapshots (`CurrentVersion` pointer); own tables via `internal/tablekit`, DDL pinned by `internal/ddlgen`
- Does not import `gllm` (only produces rendered text)

### Usage
See [gprompt README](gprompt/README.md).

## gconc

### Overview
`gconc` is a unified concurrent task pool built on fixed workers and a buffered task queue.

### Component
Provides a single `*Pool` type with:
- non-blocking / timeout / blocking task submission
- graceful & immediate shutdown
- error collection & callback
- panic-safe worker pool
- runtime stats

### Features
- Flexible concurrency control
- Task queue management
- Graceful shutdown and error collection
- Panic-safe worker pool
- Thread-safe

### Usage
For usage examples, refer to [gconc usage](gconc/README.md)

## gsetting

### Overview
`gsetting` is a configuration management component based on database key-value storage, supporting multiple data types and encryption.

### Features
- Supports json/toml/yaml/string/int/bool/float types
- Supports encrypted storage
- Based on GORM

## dbaccess

### Overview
`dbaccess` is a database client component collection providing encapsulation and connection management for multiple databases.

### Sub-components
- **dbgorm**: MySQL/PostgreSQL/SQLite database client, based on GORM
- **gormdao**: Generic DAO, wrapping basic CRUD with generic entities, soft-delete filtering, transaction binding and common query conditions (formerly `genericdao`)
- **gormplugin**: GORM multi-tenant plugin: injects a scope condition into SELECT/UPDATE/DELETE, resolves the scope with a three-state `Resolver` (unset / all-tenants / by-value) and supports fail-closed `MissingScope`
- **dbredis**: Redis client, based on go-redis
- **dbes**: Elasticsearch client, based on official client

### Features
- Unified configuration interface
- Integrated logging
- Connection pool configuration support
- Timeout control support

### Usage
For usage examples, refer to [dbaccess usage](dbaccess/README.md)

## dict

### Overview
`dict` is a general-purpose data dictionary component: a **type + code-value** two-level model with an optional tree hierarchy and type-level / item-level `extra` JSON. Dictionaries become operational data instead of enums hardcoded in every service.

### Features
- Types are identified by a **globally unique `code`**, and the type table carries **no grouping / namespace column at all** (same as RuoYi, yudao and JeecgBoot) — in a shared database the `code` namespace is therefore shared, and cross-module naming relies on convention
- Items reference their type by the natural key `type_code` and keep a materialized `path` + `level`, so a whole type is read in one query and assembled into a tree in memory
- Fail-closed reads with distinguishable sentinel errors (`ErrTypeNotFound` / `ErrTypeDisabled` / `ErrItemNotFound` / `ErrItemDisabled`)
- `BatchExists` validates up to 1000 code values in a single query
- **No built-in cache** (every read hits the database), but a `Source` seam is kept for a cache decorator
- Hard delete, a single write entry point (`AdminAPI`) that maintains every tree invariant, plus `CheckIntegrity` for drift detection
- Tables are meant to be **shared by several services in one database**: `dict.New` auto-migrates by default (idempotent); for a shared database, or when the runtime account has no DDL privileges, pass `dict.WithoutAutoMigrate()` and let the release pipeline run `dict.Migrate(db)` instead. Since `code` is globally unique, each service must check naming before onboarding

### Usage
For usage examples, refer to [dict usage](dict/README.md)

## distlock

### Overview
`distlock` is a Redis-based distributed lock with always-on auto-renewal, lease-level loss notification, and a best-effort leader election built on the same lease core. It also ships an in-process form for single-replica deployments. It is an **efficiency lock**, not a correctness lock (no fencing token) — see [distlock README](distlock/README.md) for the exact safety boundaries.

### Features
- Driver is chosen by `Config.Driver` and registered by driver subpackages (`distlock/driver/redis`, `distlock/driver/memory`); one backend per process — `redis` for cross-process mutual exclusion, `memory` for process-local use (single replica, CLI, local dev — **not** multi-replica)
- Core package has zero backend dependencies (only `google/uuid`); `RedisConfig` is pure data and the redis driver owns its connection pool (`Close` releases it)
- `Lease` handle with always-on auto-renewal; `Lost()` / `Context()` / `Cause()` for loss notification
- Distinguishable outcomes via sentinel errors: busy (`ErrLocked`), lease lost (`ErrLockLost` / `ErrRenewFailed`), acquire timeout (`ErrAcquireTimeout`), invalid config (`ErrInvalidConfig`), backend not registered (`ErrDriverNotRegistered`), closed (`ErrClosed`), storage failure
- Slow-failing renewals keep retrying inside the renew window (at least two attempts fit) instead of killing a healthy lease; a loss is declared no earlier than the deadline and never indefinitely postponed
- Blocking `Acquire` (capped exponential backoff with full jitter) and non-blocking `TryAcquire`; `Release` is idempotent and every concurrent caller gets the same result
- Observability via construction-time `Hooks` (`OnAcquire` / `OnRenew` / `OnLost` / `OnRelease`, all carrying `ctx`)
- **Leader election** on the same lease core: k8s-style `OnStartedLeading` / `OnStoppedLeading` callbacks, step-down only on a real lease loss

### Usage
```go
// import _ "github.com/morehao/golib/distlock/driver/redis"
locker, err := distlock.New(distlock.Config{
	Driver: distlock.DriverRedis, // distlock.DriverType; a misspelt constant fails to compile
	Redis:  &distlock.RedisConfig{Addr: "10.0.0.8:6379", Password: "***"},
}) // one per process
if err != nil {
	// ErrInvalidConfig / ErrDriverNotRegistered / connect failure.
	// locker is a nil interface here: only defer Close after this check.
	return err
}
defer locker.Close()
// or, for single-replica deployments: distlock.DriverMemory + blank import distlock/driver/memory

lease, err := locker.TryAcquire(ctx, "order:pay:10086", 30*time.Second)
if errors.Is(err, distlock.ErrLocked) {
	// busy: normal contention, not an error
	return
}
if err != nil {
	// storage failure or invalid config
	return
}
defer lease.Release(context.Background()) // lease is non-nil only past this point

// Wire lease end to the work context so the critical section aborts on lock loss
workCtx, cancel := context.WithCancel(ctx)
defer cancel()
stop := context.AfterFunc(lease.Context(), cancel)
defer stop()
```

### Leader election
```go
elector, err := distlock.NewLeaderElector(locker, distlock.LeaderConfig{
	Key: "svc:leader", // required, identical across the cluster
	TTL: 15 * time.Second,
})
err = elector.Run(ctx, distlock.Callbacks{
	OnStartedLeading: func(ctx context.Context) { runSingletonWork(ctx) },
	OnStoppedLeading: func(cause error) { /* nil: normal; non-nil: lease lost */ },
})
```

## filestore

### Overview
`filestore` is the **file business layer** on top of `storage` (S3 / local): it adds persisted metadata, global content-hash deduplication, upload tasks (multipart / presigned direct upload), and presigned-URL issuing/verification. `core_file_blob` is the globally shared content registry, `core_file` is the business reference, and `core_file_upload` is the upload task.

### Features
- Upload task state machine: `uploading -> completing -> completed`, abnormal paths land in `aborted` / `expired` / `failed`
- Global deduplication: all apps in the same storage domain share one registered content; each successful upload/reuse creates an independent File
- Delete only soft-deletes the current app's File; physical objects are never reclaimed
- Multipart upload tasks and presigned direct upload / download issuing and verification
- Owns its tables; `New`/`Init` auto-migrate by default (idempotent), or pass `WithoutAutoMigrate()` and run `filestore.Migrate(db)` from the release pipeline
- Complete MySQL and PostgreSQL DDL in [filestore README](filestore/README.md)

### Usage
See [filestore README](filestore/README.md).

## gexcel

### Overview
`gexcel` is a simple wrapper around `excelize`, supporting convenient Excel file read/write through structs.

Both reading and writing Excel require defining a struct, with struct fields specifying Excel-related information through tags (`ex`).

### Features
- Define Excel column mapping through struct tags
- Support reading and writing Excel files
- Support data validation based on validator

### Usage
For usage examples, refer to [gexcel usage](gexcel/README.md)

## gast

### Overview
`gast` is a Go AST syntax tree operation tool, supporting AST analysis and code generation.

### Features
- Support function/method lookup
- Support interface method addition
- Support constant addition
- Syntax tree traversal and manipulation

## gauth

### Overview
`gauth` is an authentication component containing JWT authentication capabilities.

### Sub-components
- **jwtauth**: Generic JWT signing and parsing, supports HS256 algorithm, supports renewal

### Features
- Generic JWT signing and parsing
- Token renewal support
- Token blacklist support

### Usage
For usage examples, refer to [jwtauth usage](gauth/jwtauth/README.md)

## gcrypto

### Overview
`gcrypto` is an encryption/decryption component providing common symmetric and asymmetric encryption functions.

### Sub-components
- **aes**: Supports AES-128/192/256, GCM mode (recommended) and CBC mode
- **rsa**: Supports encryption, decryption, signing, verification, PEM format keys
- **bcrypt**: Password hashing and verification

### Features
- Environment variable configuration for keys
- GCM mode provides authenticated encryption
- RSA supports multiple padding modes

### Usage
For usage examples, refer to [gcrypto usage](gcrypto/README.md)

## gerror

### Overview
`gerror` is an error handling component providing business error code encapsulation, supporting error chains and call stacks.

### Features
- Supports errors.Is/As
- Error chain wrapping
- Call stack recording
- Business error code specification

## glog

### Overview
`glog` is a logging component exposing a unified `Logger` interface with pluggable drivers (zap / log/slog), providing high-performance structured logging.

### Features
- Pluggable drivers: `zap` (default) and `log/slog`, sharing one API and config
- Console/File output with daily directories and size/backup/age rotation
- Dual-file mode per file writer: `_full` (all levels) and `_wf` (warn and above)
- Automatic context field extraction: OTel trace fields and custom `ExtraKeys`
- Structured logging (`Infow`/`Warnw`/...)
- Desensitization hooks: `WithFieldHookFunc` (fields) and `WithMessageHookFunc` (message)
- High-performance log writing

### Usage
See [glog usage](glog/README.md)

## gtrace

### Overview
`gtrace` is an OpenTelemetry Trace initialization component supporting distributed tracing.

### Features
- OTLP gRPC/HTTP export support
- Exporter disable mechanism
- Integrated zap logging

### Usage
For usage examples, refer to [gtrace usage](gtrace/README.md)

## gtree

### Overview
`gtree` is a tree structure construction tool, a generic tree data structure building library supporting building trees from node lists.

### Features
- Provides TreeNode interface, only need to implement GetKey(), GetParentKey(), IsRoot() methods
- Orphan node handling (ignore, promote to root, error)
- Circular reference detection
- Node sorting (ID, Name, Order or multi-level combination)
- Pre-order traversal and level-order traversal

## gutil

### Overview
`gutil` is a collection of common utility functions providing commonly used tool functions during development. All functions are stateless and only touch local resources (memory, local files, local shell, local network probes); they never require injected config/clients or external services.

### Sub-components
- **random**: UUID (v7), crypto-random bytes/hex/base64, digits, and **`RandomFromSet(length, set)`** for custom charsets (with built-in `RandomCharset[Number|Alpha|Alphanumeric|Symbol]` constants)
- **string**: snake/camel/Pascal conversion, truncation, ID capitalization, trimming
- **time**: formatting, request cost, day/week/month/year ranges with offsets
- **convert**: `any` → int64/uint64/float64/string, JSON string
- **slice / copy**: diff, duplicate, contain, group, map copy
- **file**: extension helpers, exists checks, `CreateDir`, YAML loading
- **net**: local IP (`LocalIP`/`MustLocalIP`), IPv4 ↔ uint32 conversion, port probing (`CheckPort`/`CheckPortTimeout`)
- **shell**: run a local shell command and capture merged output (`ExecShell`/`ExecShellContext`, ctx-aware)
- **zip**: pack a directory or a file list into a zip (`ZipDir`/`ZipFiles`), and extract with path-traversal protection (`Unzip`)

## task

### Overview
`task` is a task scheduling component package containing cron and stateful async task sub-packages, both persisting execution records via GORM and integrating glog logging and gtrace distributed tracing.

### Sub-components
- **gcron**: Cron tasks, based on `robfig/cron/v3`, supporting second-level cron, multi-instance distributed lock mutual exclusion, and execution record persistence
- **gasync**: Stateful async task center: per-type handlers, status/cancel/replay, per-attempt records, lease-based single-execution across instances, poll / poll+notifier wake-ups, and a remote HTTP source

### Features
- Second-level cron expressions and custom timezone
- Multi-instance distributed lock mutual exclusion (with optional auto-renewal; lock loss cancels the handler and records `lock_lost`)
- Per-task execution timeout and in-process overlap prevention (gcron)
- Retry, timeout, retention, and priority
- Automatic execution record persistence (idempotent re-registration on restart; re-registration never overwrites the stored `status`, so an operator `Disable` survives restarts)
- Optional built-in stale-`running` reaper and run-record retention (`StaleRunningCutoff` / `RunRetention`, off by default)
- gasync: in-flight lease renewal (`LeaseTTL/3`), `Release` on shutdown, and an opt-in maintenance loop (`manager.Start`) that reaps stuck tasks and cleans terminal records by `Retention`
- Automatic TraceID/RequestID/RunID injection and logging (string primary key as task/run identifier)
- Cross-process trace propagation
- Graceful shutdown: `Client.Close`, `Server.ShutdownContext` (gasync), `Scheduler.Stop(ctx)` (gcron)

### Usage
For usage examples, refer to [task usage](task/README.md)

## protocol

### Overview
`protocol` is a protocol-related component collection providing HTTP client encapsulation.

### Sub-components
- **ghttp**: Enhanced HTTP client (self-built `net/http`, no third-party deps), supports struct mapping, connection pool, smart retry, response size limit and streaming
- **gresty**: Equivalent HTTP client built on Resty (rc.4), sharing the same contract/config/log fields; drop-in interchangeable with ghttp, with embedded `*resty.Client` for native resty capabilities (SSE/multipart)

### Features
- Struct automatic mapping support
- Connection pool optimization
- Smart retry mechanism (no retry for 4xx, retry for 5xx)
- SSE long connection support
- Rich configuration options

### Usage
For usage examples, refer to [ghttp usage](protocol/ghttp/README.md)

## storage

### Overview
`storage` is a unified object storage component supporting multiple cloud providers with a consistent API.

### Supported Providers
- AWS S3
- MinIO
- Alibaba Cloud OSS
- Tencent Cloud COS
- Volcano Engine TOS
- Qiniu Cloud Kodo

### Features
- Unified API across all providers
- Multipart upload support (resumable local sessions with TTL reclamation)
- Presigned URL generation (GET/PUT/PUT part; HMAC-signed token bound to bucket/key/op)
- Object listing with prefix/delimiter and continuation-token pagination
- Batch operations (delete, copy)
- URI + PathBuilder helpers for standardized resource identifiers and public URLs
- Local filesystem driver so a business service can act as the object storage itself

### Usage
For usage examples, see [storage README](storage/README.md).

## ratelimit

### Overview
`ratelimit` is a rate limiting component: distributed rate limiting on Redis (redis_rate GCRA token bucket), with automatic degradation to a local token bucket when Redis is unavailable.

### Features
- Redis rate limiting (go-redis-rate, GCRA token bucket)
- Automatic fail-over to in-process rate limiting (fail-open) when Redis is down, with exponential-backoff probing and automatic switch-back on recovery
- Degradation/recovery events can be logged via `WithLogger`
- `Close()` releases background goroutines

### Notes
- During fail-over, each process uses its own local limiter; in multi-instance deployments the aggregate limit is roughly `instances × configured rate`, and quotas are not shared across instances
- `Rate`/`Burst`/`Period`/`CleanupInterval` must be positive, otherwise `NewLimiter` returns an error

## gllm

### Overview
`gllm` is the LLM access configuration layer: it resolves a config value object into an eino `model.ToolCallingChatModel`. It answers *which provider, which model, what happens on failure* — not *how to talk to a vendor*, which is already covered by eino-ext components.

### Features
- Value-object config with frozen field names (`providers` / `models` / `allow_degraded`), no config-file dependency
- Call sites name the model directly: the `models` key *is* the model name, so no invented intermediate layer sits between provider and model
- Startup-time validation via `Resolve` — config errors surface before the first call, not on it
- Explicit, detectable degradation: a missing API key falls back to a built-in fake model with `Model.Degraded = true` instead of failing startup
- Error classification into a reserved code range (`120000-120099`) with a retryability matrix
- Driver registry with capability declarations; the core depends on eino only, never on eino-ext

### Supported Drivers
- `openai` — OpenAI and every OpenAI-compatible endpoint (DeepSeek, DashScope compatible mode, Ark, vLLM, Ollama, …); see `gllm/driver/openai`
- `fake` — built-in fallback, auto-registered

### Notes
- No vendor protocol implementations; protocol lives in eino-ext, drivers only wire and register
- No retry loop inside the library — it exposes `Retryable` plus recommended backoff constants so the caller or an eino callback owns retries
- `base_url` is passed through verbatim — write it exactly as the vendor documents it (OpenAI's includes `/v1`, DeepSeek's does not)
- Adding a driver is three things: implement `gllm.Factory`, call `gllm.Register` in `init()`, optionally declare capabilities / `WithNoAuth`

### Usage
For usage examples, see [gllm README](gllm/README.md).
For a step-by-step adoption guide, see [gllm integration guide](docs/gllm-integration-guide.md).

## gtest

### Overview
`gtest` is a lightweight testing toolkit aligned with idiomatic Go testing. It is **not a test framework**: no inheritance, no forced global state — semantics stay `t.Run` / `t.Fatal` / `t.Cleanup`, and assertions use `testify` or plain `if`.

### Sub-components
- **gtest**: env source (`LoadEnv` / `Source`), default DSN constants, `Golden`, `Eventually`, `CopyTree`, `Start` (app wiring)
- **gtest/dbtest**: per-test isolated database (`New` + `Migrate` + `DropAll`)
- **gtest/httptest**: `NewContext(opts...)`, `NewRequest`/`Do`/`Decode`, `StartServer` (random port)
- **gtest/storagetest**: `FakeS3`, full-semantics `NewMem`, `StorageCases()` + `RunCases`, `PresignLiveCases()`

### Usage
See [gtest README](gtest/README.md).

## gvalidate

### Overview
`gvalidate` is a struct-validation component wrapping `go-playground/validator/v10` with zh-CN messages and structured field errors, so validation failures are returned as readable, per-field results rather than raw validator errors.

### Features
- `Check(data any) error` — validate a struct, returning `Errors` (`[]*FieldError`) with field + message
- `Errors.First()` / `Errors.ToMap()` and `AsErrors(err)` for ergonomic handling
- `RegisterValidation(tag, fn)` to add custom rules (thread-safe, initialized once)
- Built-in zh-CN translations and lazy singleton initialization

## lifecycle

### Overview
`lifecycle` is an application lifecycle management and graceful-shutdown library built on the standard library only (logging via `glog`). It replaces a bare `http.ListenAndServe` hard-close — which cuts off in-flight requests — with coordinated shutdown.

### Features
- **Zero third-party dependencies**: standard library only (plus `glog` for logging)
- **Multiple triggers**: system signals (SIGTERM/SIGINT), explicit `Exit()`, or an actor returning an error (fail-fast)
- **Context broadcast**: one shutdown signal that background tasks / consumers / cron jobs cooperate on
- **HTTP graceful drain**: `http.Server.Shutdown(ctx)` waits for in-flight requests
- **Staged closers**: `AddCloser`/`AddCloseFunc` with stage ordering; `AddActor` for supervised goroutines
- `Default()`/`New()`/`SetInstance` for a process-wide lifecycle instance

### Usage
See [lifecycle README](lifecycle/README.md).