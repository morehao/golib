# filestore

对象存储之上的**文件业务层**：在 `storage`（S3 / 本地）之上补齐落库元数据、按内容哈希去重、
分片上传会话与预签名 URL 的签发/校验。

- 内容与元数据分离：`core_file_blob` 只记物理文件（内容哈希、大小、存储路径），`core_file`
  记录逻辑文件（文件 ID、名称、状态、业务场景），内容信息不冗余存储；
- 上传状态机：`uploading -> merging -> completed`，异常路径落 `aborted`；
- 去重：同一 app 内相同内容只存一份。重复上传创建独立的 File，共享 Blob。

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

- `WithoutAutoMigrate()` 是**构造选项**（函数式选项模式），只关掉 `New` 的**隐式**建表；
  显式 `filestore.Migrate(db)` 永远执行；
- 要交给 DBA 手工执行，用文末[附录：手工建表 DDL](#附录手工建表-ddl)，或
  `go run internal/ddlgen/main.go filestore` 从 `model.go` 的 gorm tag 重新生成。

> **为什么组件敢在 `New` 里建表？** GORM 官方建议"生产环境改用版本化迁移，别依赖 AutoMigrate"，
> 那条建议针对的是**应用自己**的表（表多、变更频繁、需要可回滚的版本历史）。本组件只拥有两张固定的小表，
> schema 完全由组件版本决定，升级组件本就该跟着升级表结构。同类先例是
> [`casbin-gorm-adapter`](https://github.com/apache/casbin-gorm-adapter)：构造时 `AutoMigrate`，
> 需要时用 `TurnOffAutoMigrate(db)` 关掉（本库用构造选项表达同一意图，更贴合本仓既有的 Option 风格）。
> 因此取舍是**默认建表 + 显式退出选项**。
>

### 2. 初始化

```go
fs, err := filestore.New(db, st, bucket,
    filestore.WithSignSecret("..."),        // 预签名 token 的签名密钥
    filestore.WithMaxUploadBytes(5<<30),    // 单次上传上限，<=0 不限制
)
```

- `db` 为 `*gorm.DB`，`st` 为 `storage.Storage`（本组件不负责连接与 bucket 生命周期）；
- 需要自行掌控 DDL 时传 `filestore.WithoutAutoMigrate()`（见上）；
- `New` 在 `db == nil` 时返回 `ErrInvalidArgument`；
- 包级单例写法 `filestore.Init(db, st, bucket)` + `filestore.Get(...)` 也可用，
  但 `Init` 初始化失败会 panic（在启动阶段调用），推荐显式注入 `New`。

### 3. 常用操作

```go
// 一次性上传（内部流式 + 落库 + 去重）
detail, err := fs.Upload(ctx, filestore.UploadRequest{
    ContentHash: hash, Reader: r, Name: "a.png", MimeType: "image/png", Size: n, Scene: "avatar",
})

// 查 / 读 / 预签名 / 删
id := detail.ID
detail, err = fs.Get(ctx, id)
rc, detail, err := fs.Open(ctx, id)
req, err := fs.PresignGet(ctx, id, filestore.WithExpires(time.Hour))
err = fs.Delete(ctx, id)

// 分片上传
session, err := fs.CreateMultipartUpload(ctx, filestore.CreateMultipartUploadRequest{
    ContentHash: zipHash, Name: "big.zip", Size: n, MimeType: "application/zip", Scene: "backup",
})
part, err := fs.PresignUploadPart(ctx, session.ID, partNum)
out, err := fs.ListParts(ctx, session.ID)
detail, err = fs.CompleteMultipartUpload(ctx, filestore.CompleteMultipartUploadRequest{
    ID: session.ID, Parts: out.Parts,
})
// 取消时改用 err = fs.AbortMultipartUpload(ctx, session.ID)

// 预签名回调（bucket/key 由 token 校验）
res, err := fs.HandlePresignedPut(ctx, bucket, key, body, contentType)

// 预签名直传（服务端代签 URL，字节不经过服务端）：
// 1) 为服务端自选的 staging key 签发预签名 PUT URL（token 绑 app）
req, err = fs.PresignPut(ctx, bucket, key, filestore.WithExpires(10*time.Minute))
// 2) 客户端直传完成后，用已在 storage 的对象登记 core_file（复用/新建 core_file_blob）
detail, err = fs.RecordUploaded(ctx, filestore.RecordUploadedRequest{
    Key: key, ContentHash: hash, Size: n, Name: "a.png", MimeType: "image/png",
})
```

导出错误（`errors.Is` 判别）：`ErrFileNotFound`、`ErrInvalidArgument`、`ErrNotMultipartUpload`、
`ErrHashMismatch`、`ErrContentExists`、`ErrSizeMismatch`。

## 查重与秒传

- `fs.ExistsByHash(ctx, hash)` 仅判断是否有未删除的 completed 文件。HTTP 查重使用 `POST /files/exists-by-hash`，业务数据只包含 `exists`。
- `fs.FindByHash(ctx, hash)` 返回最近创建的已完成文件、命中标志和错误。哈希和存储 URI 均无法唯一标识文件。
- 调用方确认复用权限后使用 `fs.UploadByHash(ctx, filestore.UploadByHashRequest{ContentHash: hash, Name: name})`。命中返回新文件、true 和 nil，未命中返回 nil、false 和 nil。没有公开的 HTTP 秒传路由。
- 正在上传的内容不可复用，重复写入返回 `ErrUploadInProgress`。分片响应使用 `multipart_upload_id`，所有文件操作传 `file_id`。

## 表与索引

`core_file.blob_id` 引用 `core_file_blob.id`，由组件维护引用关系。逻辑文件软删除，最后一个引用消失后回收物理内容。唯一索引为 `uk_app_content_hash(app_id, content_hash)`。

旧库升级前停写并备份。按实际索引名核对一次性迁移脚本 [MySQL 8](migrations/mysql.sql) 或 [PostgreSQL](migrations/postgres.sql)。MySQL DDL 会隐式提交。先把原 `core_file` 改名为 `core_file_blob`，再把 `core_file_upload` 改名为 `core_file`，最后将文件表的 `file_id`、`upload_id` 分别改为 `blob_id`、`multipart_upload_id` 并按附录调整索引。核对行数及关联 ID 后再启动。Migrate 不自动转换旧表。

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
  `updated_at` datetime(3) NOT NULL,
  `app_id` varchar(64) NOT NULL DEFAULT '' COMMENT '业务线标识',
  `content_hash` varchar(64) NOT NULL DEFAULT '' COMMENT '内容哈希（app 内唯一）',
  `size` bigint NOT NULL DEFAULT 0,
  `storage_uri` varchar(512) NOT NULL DEFAULT '',
  PRIMARY KEY (`id`),
  UNIQUE INDEX `uk_app_content_hash` (`app_id`,`content_hash`)
);

CREATE TABLE `core_file` (
  `id` varchar(36),
  `created_at` datetime(3) NULL,
  `updated_at` datetime(3) NULL,
  `deleted_at` datetime(3) NULL,
  `app_id` varchar(64) NOT NULL DEFAULT '' COMMENT '业务线标识',
  `blob_id` varchar(36) NOT NULL DEFAULT '',
  `multipart_upload_id` varchar(128) NOT NULL DEFAULT '',
  `name` varchar(256) NOT NULL DEFAULT '',
  `mime_type` varchar(128) NOT NULL DEFAULT '',
  `status` varchar(32) NOT NULL DEFAULT 'uploading',
  `scene` varchar(64) NOT NULL DEFAULT '',
  PRIMARY KEY (`id`),
  INDEX `idx_core_file_deleted_at` (`deleted_at`),
  INDEX `idx_core_file_blob_id` (`blob_id`),
  INDEX `idx_core_file_multipart_upload_id` (`multipart_upload_id`),
  INDEX `idx_core_file_status` (`status`),
  INDEX `idx_core_file_scene` (`scene`)
);
```

### PostgreSQL

```sql
CREATE TABLE "core_file_blob" (
  "id" varchar(36),
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "app_id" varchar(64) NOT NULL DEFAULT '',
  "content_hash" varchar(64) NOT NULL DEFAULT '',
  "size" bigint NOT NULL DEFAULT 0,
  "storage_uri" varchar(512) NOT NULL DEFAULT '',
  PRIMARY KEY ("id")
);

CREATE UNIQUE INDEX IF NOT EXISTS "uk_app_content_hash" ON "core_file_blob" ("app_id","content_hash");

COMMENT ON COLUMN "core_file_blob"."app_id" IS '业务线标识';

COMMENT ON COLUMN "core_file_blob"."content_hash" IS '内容哈希（app 内唯一）';

CREATE TABLE "core_file" (
  "id" varchar(36),
  "created_at" timestamptz,
  "updated_at" timestamptz,
  "deleted_at" timestamptz,
  "app_id" varchar(64) NOT NULL DEFAULT '',
  "blob_id" varchar(36) NOT NULL DEFAULT '',
  "multipart_upload_id" varchar(128) NOT NULL DEFAULT '',
  "name" varchar(256) NOT NULL DEFAULT '',
  "mime_type" varchar(128) NOT NULL DEFAULT '',
  "status" varchar(32) NOT NULL DEFAULT 'uploading',
  "scene" varchar(64) NOT NULL DEFAULT '',
  PRIMARY KEY ("id")
);

CREATE INDEX IF NOT EXISTS "idx_core_file_scene" ON "core_file" ("scene");

CREATE INDEX IF NOT EXISTS "idx_core_file_status" ON "core_file" ("status");

CREATE INDEX IF NOT EXISTS "idx_core_file_multipart_upload_id" ON "core_file" ("multipart_upload_id");

CREATE INDEX IF NOT EXISTS "idx_core_file_blob_id" ON "core_file" ("blob_id");

CREATE INDEX IF NOT EXISTS "idx_core_file_deleted_at" ON "core_file" ("deleted_at");

COMMENT ON COLUMN "core_file"."app_id" IS '业务线标识';
```
