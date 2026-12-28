# filestore

对象存储之上的**文件业务层**：在 `storage`（S3 / 本地）之上补齐落库元数据、全局内容去重、
上传任务（分片 / 预签名直传）与预签名 URL 的签发/校验。

- **三表职责拆分**：
  - `core_file_blob`：全局内容登记（content_hash 全局唯一、size、mime_type、storage_uri），
    只登记已完成、可读、校验通过的对象，**跨应用共享**，无 app_id、无软删除；
  - `core_file`：业务引用（app_id、blob_id、name、scene），软删除只作用于它；
  - `core_file_upload`：分片上传 / 预签名直传的任务（mode、status、file_id、expected_* 等）。
- **全局去重**：同一存储域内所有应用共享一份已登记内容；每次成功上传或授权复用产生独立的 File。
- **删除只软删除 File**：不统计引用、不删 Blob、不调用存储端删除，也不做物理对象回收。
- **上传任务状态机**：`uploading -> completing -> completed`，异常路径落 `aborted` / `expired` / `failed`。

## 快速接入

### 1. 建表（默认自动完成）

`filestore.New` / `filestore.Init` **默认建表**（幂等 `AutoMigrate`），常规接入不需要额外步骤：

```go
fs, err := filestore.New(db, st, bucket) // 内部已调用 Migrate，表不存在就建
```

需要自己掌控 DDL 的部署——多个服务共库、DDL 只能有一个执行者，或运行时账号没有
`CREATE/ALTER` 权限——传 `filestore.WithoutAutoMigrate()` 关掉隐式建表，改由发布流程用专用账号显式执行一次：

```go
// 发布流程 / 迁移 Job（专用账号，有 DDL 权限）
if err := filestore.Migrate(db); err != nil {
    return err
}

// 服务侧（账号只有 DML 权限）
fs, err := filestore.New(db, st, bucket, filestore.WithoutAutoMigrate())
```

- `WithoutAutoMigrate()` 是**构造选项**，只关掉 `New` 的**隐式**建表；显式 `filestore.Migrate(db)` 永远执行；
- 要交给 DBA 手工执行，用文末[附录：手工建表 DDL](#附录手工建表-ddl)，或
  `go run internal/ddlgen/main.go filestore` 从 `model.go` 的 gorm tag 重新生成。

### 2. 初始化

```go
fs, err := filestore.New(db, st, bucket,
    filestore.WithSignSecret("..."),        // 预签名 token 的签名密钥
    filestore.WithMaxUploadBytes(5<<30),    // 单次上传上限，<=0 不限制
    filestore.WithAppScope(),               // 多应用部署必须开启（按 app 隔离 File / Upload）
)
```

- `db` 为 `*gorm.DB`，`st` 为 `storage.Storage`；
- `WithAppScope()` 只给 `core_file` / `core_file_upload` 注册 AppScope；`core_file_blob` 是全局共享内容，不注册；
- 多应用部署必须启用 `WithAppScope()`，缺少应用上下文时拒绝访问；单租户保持默认可用。

### 3. 常用操作

```go
// 一次性上传（内部流式计算 SHA-256 / 大小 / MIME，落库 + 全局去重）
detail, err := fs.Upload(ctx, filestore.UploadRequest{
    Reader: r, Name: "a.png", Scene: "avatar",
    ContentHash: hash, Size: n, // 可选预期值：不匹配会被拒
})

// 查 / 读 / 预签名 / 删
id := detail.ID
detail, err = fs.Get(ctx, id)
rc, detail, err := fs.Open(ctx, id)
req, err := fs.PresignGet(ctx, id, filestore.WithExpires(time.Hour))
err = fs.Delete(ctx, id) // 仅软删除当前应用的 File

// 授权复用：以有权限的源 File 创建新的引用（不产生新对象）
copied, err := fs.Reuse(ctx, sourceFileID, "new-name.png", "scene")

// 上传任务（分片上传 / 预签名直传共用）
up, err := fs.CreateUpload(ctx, filestore.CreateUploadRequest{Mode: filestore.UploadModeMultipart, Name: "big.zip"})
part, err := fs.PresignUploadPart(ctx, up.ID, partNum)
out, err := fs.ListParts(ctx, up.ID)
detail, err = fs.CompleteUpload(ctx, filestore.CompleteUploadRequest{ID: up.ID, Parts: out.Parts})
// 取消：err = fs.AbortUpload(ctx, up.ID)

// 预签名直传：CreateUpload(mode=presigned) -> PresignPut -> 客户端 PUT -> CompleteUpload
up, err = fs.CreateUpload(ctx, filestore.CreateUploadRequest{Mode: filestore.UploadModePresigned, Name: "a.png"})
req, err = fs.PresignPut(ctx, up.ID, filestore.WithExpires(10*time.Minute))
detail, err = fs.CompleteUpload(ctx, filestore.CompleteUploadRequest{ID: up.ID})

// 预签名回调（bucket/key 由 token 校验）
res, err := fs.HandlePresignedPut(ctx, bucket, key, body, contentType)
```

导出错误（`errors.Is` 判别）：`ErrFileNotFound`、`ErrUploadNotFound`、`ErrInvalidArgument`、
`ErrNotMultipartUpload`、`ErrUploadModeMismatch`、`ErrUploadInProgress`、`ErrUploadExpired`、
`ErrUploadNotActive`、`ErrHashMismatch`、`ErrSizeMismatch`。

## 破坏性变更（旧接口 -> 新接口）

允许破坏性变更，不保留旧接口兼容层。`Get` / `Open` / `PresignGet` / `Delete` 保留。

| 旧入口 | 新行为 |
|---|---|
| `FindByHash` / `ExistsByHash` / `UploadByHash` | 已移除；知道哈希不能获得其他应用的文件或推断其存在 |
| `FindIDByStorageURI` | 已移除；不得凭 storage_uri 反查文件 |
| `CreateMultipartUpload` | 改为 `CreateUpload(mode=multipart)`，返回 `Upload`（任务 ID 为 `upload_id`） |
| `PresignUploadPart(ctx,fileID,part)` | 改为 `PresignUploadPart(ctx, uploadID, part)` |
| `CompleteMultipartUpload` | 改为 `CompleteUpload`，返回 `File` |
| `ListParts(ctx,fileID)` / `AbortMultipartUpload` | 改为按 `upload_id`：`ListParts` / `AbortUpload` |
| `PresignPut(ctx,bucket,key)` | 改为 `PresignPut(ctx, uploadID)`，签名绑定任务候选 key |
| `RecordUploaded` | 并入 `CompleteUpload` |
| `/files/exists-by-hash` | 已移除 |
| `/files/multipart/*`（fileID） | 改为 `/uploads/*`（uploadID） |
| 响应 `storage_uri` / `blob_id` / `status`（File）| 已移除；File 返回名称、场景及内容元数据 |

## 表与索引

`core_file.blob_id` 引用 `core_file_blob.id`。`core_file_blob.content_hash` 全局唯一
（`uk_core_file_blob_content_hash`），`core_file_blob.storage_uri` 唯一（`uk_core_file_blob_storage_uri`）。
`core_file` 有 `idx_core_file_blob_id`；`core_file_upload` 有 `(status, expires_at)` 索引与
`file_id` 唯一索引（完成前可为多行 NULL）。相同应用可多次引用同一 Blob，不对 `(app_id, blob_id)` 加唯一约束。

旧库升级前停写并备份。离线迁移脚本与回填工具见 [migrations](migrations/) 目录。
`filestore.Migrate` 在检测到旧结构或混合结构时会在任何 DDL 之前拒绝启动并提示离线迁移。

## 附录：手工建表 DDL

下面就是 `filestore.Migrate(db)` 实际执行的语句，由 `go run internal/ddlgen/main.go filestore`
从 `model.go` 的 gorm tag 离线生成（**不手写**，避免 DDL 与实体漂移）。改完 gorm tag 后请重新生成并同步本节。

- MySQL 8.0+：`ENGINE` / `CHARSET` 取服务端默认（InnoDB + utf8mb4）。要显式指定可在迁移前
  `db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4")`。

### MySQL

```sql
CREATE TABLE `core_file_blob` (
  `id` varchar(36),
  `created_at` datetime(3) NOT NULL,
  `content_hash` varchar(64) NOT NULL COMMENT '内容哈希(SHA-256,全局唯一)',
  `size` bigint NOT NULL DEFAULT 0 COMMENT '实际字节数',
  `mime_type` varchar(128) NOT NULL DEFAULT '' COMMENT '服务端识别的内容类型',
  `storage_uri` varchar(512) NOT NULL COMMENT '规范化后的存储地址(全局唯一)',
  PRIMARY KEY (`id`),
  UNIQUE INDEX `uk_core_file_blob_content_hash` (`content_hash`),
  UNIQUE INDEX `uk_core_file_blob_storage_uri` (`storage_uri`)
);

CREATE TABLE `core_file` (
  `id` varchar(36),
  `created_at` datetime(3) NULL,
  `updated_at` datetime(3) NULL,
  `deleted_at` datetime(3) NULL,
  `app_id` varchar(64) NOT NULL DEFAULT '' COMMENT '业务线标识',
  `blob_id` varchar(36) NOT NULL DEFAULT '' COMMENT '内容ID',
  `name` varchar(256) NOT NULL DEFAULT '' COMMENT '原始文件名',
  `scene` varchar(64) NOT NULL DEFAULT '' COMMENT '业务场景',
  PRIMARY KEY (`id`),
  INDEX `idx_core_file_deleted_at` (`deleted_at`),
  INDEX `idx_core_file_blob_id` (`blob_id`)
);

CREATE TABLE `core_file_upload` (
  `id` varchar(36),
  `created_at` datetime(3) NULL,
  `updated_at` datetime(3) NULL,
  `deleted_at` datetime(3) NULL,
  `app_id` varchar(64) NOT NULL DEFAULT '' COMMENT '业务线标识',
  `file_id` varchar(36) COMMENT '结果文件ID(完成前为NULL)',
  `mode` varchar(32) NOT NULL DEFAULT '' COMMENT '上传模式',
  `status` varchar(32) NOT NULL DEFAULT 'uploading' COMMENT '任务状态',
  `name` varchar(256) NOT NULL DEFAULT '' COMMENT '原始文件名',
  `scene` varchar(64) NOT NULL DEFAULT '' COMMENT '业务场景',
  `expected_hash` char(64) COMMENT '预期内容哈希(可空)',
  `expected_size` bigint COMMENT '预期字节数(可空,NULL未知,0空文件)',
  `storage_uri` varchar(512) NOT NULL DEFAULT '' COMMENT '候选对象地址',
  `multipart_upload_id` varchar(512) NOT NULL DEFAULT '' COMMENT '存储端分片会话ID',
  `expires_at` datetime(3) NOT NULL COMMENT '上传请求截止时间',
  `completed_at` datetime(3) NULL COMMENT '成功提交时间(可空)',
  PRIMARY KEY (`id`),
  INDEX `idx_core_file_upload_deleted_at` (`deleted_at`),
  UNIQUE INDEX `uk_core_file_upload_file_id` (`file_id`),
  INDEX `idx_core_file_upload_status_expires_at` (`status`,`expires_at`)
);
```

### PostgreSQL

```sql
CREATE TABLE "core_file_blob" (
  "id" varchar(36),
  "created_at" timestamptz NOT NULL,
  "content_hash" varchar(64) NOT NULL,
  "size" bigint NOT NULL DEFAULT 0,
  "mime_type" varchar(128) NOT NULL DEFAULT '',
  "storage_uri" varchar(512) NOT NULL,
  PRIMARY KEY ("id")
);

CREATE UNIQUE INDEX IF NOT EXISTS "uk_core_file_blob_storage_uri" ON "core_file_blob" ("storage_uri");

CREATE UNIQUE INDEX IF NOT EXISTS "uk_core_file_blob_content_hash" ON "core_file_blob" ("content_hash");

COMMENT ON COLUMN "core_file_blob"."content_hash" IS '内容哈希(SHA-256,全局唯一)';

COMMENT ON COLUMN "core_file_blob"."size" IS '实际字节数';

COMMENT ON COLUMN "core_file_blob"."mime_type" IS '服务端识别的内容类型';

COMMENT ON COLUMN "core_file_blob"."storage_uri" IS '规范化后的存储地址(全局唯一)';

CREATE TABLE "core_file" (
  "id" varchar(36),
  "created_at" timestamptz,
  "updated_at" timestamptz,
  "deleted_at" timestamptz,
  "app_id" varchar(64) NOT NULL DEFAULT '',
  "blob_id" varchar(36) NOT NULL DEFAULT '',
  "name" varchar(256) NOT NULL DEFAULT '',
  "scene" varchar(64) NOT NULL DEFAULT '',
  PRIMARY KEY ("id")
);

CREATE INDEX IF NOT EXISTS "idx_core_file_blob_id" ON "core_file" ("blob_id");

CREATE INDEX IF NOT EXISTS "idx_core_file_deleted_at" ON "core_file" ("deleted_at");

COMMENT ON COLUMN "core_file"."app_id" IS '业务线标识';

COMMENT ON COLUMN "core_file"."blob_id" IS '内容ID';

COMMENT ON COLUMN "core_file"."name" IS '原始文件名';

COMMENT ON COLUMN "core_file"."scene" IS '业务场景';

CREATE TABLE "core_file_upload" (
  "id" varchar(36),
  "created_at" timestamptz,
  "updated_at" timestamptz,
  "deleted_at" timestamptz,
  "app_id" varchar(64) NOT NULL DEFAULT '',
  "file_id" varchar(36),
  "mode" varchar(32) NOT NULL DEFAULT '',
  "status" varchar(32) NOT NULL DEFAULT 'uploading',
  "name" varchar(256) NOT NULL DEFAULT '',
  "scene" varchar(64) NOT NULL DEFAULT '',
  "expected_hash" char(64),
  "expected_size" bigint,
  "storage_uri" varchar(512) NOT NULL DEFAULT '',
  "multipart_upload_id" varchar(512) NOT NULL DEFAULT '',
  "expires_at" timestamptz NOT NULL,
  "completed_at" timestamptz,
  PRIMARY KEY ("id")
);

CREATE INDEX IF NOT EXISTS "idx_core_file_upload_status_expires_at" ON "core_file_upload" ("status","expires_at");

CREATE UNIQUE INDEX IF NOT EXISTS "uk_core_file_upload_file_id" ON "core_file_upload" ("file_id");

CREATE INDEX IF NOT EXISTS "idx_core_file_upload_deleted_at" ON "core_file_upload" ("deleted_at");

COMMENT ON COLUMN "core_file_upload"."app_id" IS '业务线标识';

COMMENT ON COLUMN "core_file_upload"."file_id" IS '结果文件ID(完成前为NULL)';

COMMENT ON COLUMN "core_file_upload"."mode" IS '上传模式';

COMMENT ON COLUMN "core_file_upload"."status" IS '任务状态';

COMMENT ON COLUMN "core_file_upload"."name" IS '原始文件名';

COMMENT ON COLUMN "core_file_upload"."scene" IS '业务场景';

COMMENT ON COLUMN "core_file_upload"."expected_hash" IS '预期内容哈希(可空)';

COMMENT ON COLUMN "core_file_upload"."expected_size" IS '预期字节数(可空,NULL未知,0空文件)';

COMMENT ON COLUMN "core_file_upload"."storage_uri" IS '候选对象地址';

COMMENT ON COLUMN "core_file_upload"."multipart_upload_id" IS '存储端分片会话ID';

COMMENT ON COLUMN "core_file_upload"."expires_at" IS '上传请求截止时间';

COMMENT ON COLUMN "core_file_upload"."completed_at" IS '成功提交时间(可空)';
```
