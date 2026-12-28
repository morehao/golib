-- filestore 全局去重：目标三表（staging 名 *_new，避免与旧 core_file / core_file_blob 同名冲突）
-- 用法：停写并备份后执行「建 staging 表」-> 运行 Go 回填工具 -> 核对报告 -> 执行「切换」。
-- 旧表保留备查；本脚本不删除旧表。
BEGIN;

-- ========== 1) 建 staging 目标三表 ==========
CREATE TABLE "core_file_blob_new" (
  "id" varchar(36),
  "created_at" timestamptz NOT NULL,
  "content_hash" varchar(64) NOT NULL,
  "size" bigint NOT NULL DEFAULT 0,
  "mime_type" varchar(128) NOT NULL DEFAULT '',
  "storage_uri" varchar(512) NOT NULL,
  PRIMARY KEY ("id")
);

CREATE UNIQUE INDEX IF NOT EXISTS "uk_core_file_blob_storage_uri_new" ON "core_file_blob_new" ("storage_uri");

CREATE UNIQUE INDEX IF NOT EXISTS "uk_core_file_blob_content_hash_new" ON "core_file_blob_new" ("content_hash");

COMMENT ON COLUMN "core_file_blob_new"."content_hash" IS '内容哈希(SHA-256,全局唯一)';

COMMENT ON COLUMN "core_file_blob_new"."size" IS '实际字节数';

COMMENT ON COLUMN "core_file_blob_new"."mime_type" IS '服务端识别的内容类型';

COMMENT ON COLUMN "core_file_blob_new"."storage_uri" IS '规范化后的存储地址(全局唯一)';

CREATE TABLE "core_file_new" (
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

CREATE INDEX IF NOT EXISTS "idx_core_file_blob_id_new" ON "core_file_new" ("blob_id");

CREATE INDEX IF NOT EXISTS "idx_core_file_deleted_at_new" ON "core_file_new" ("deleted_at");

COMMENT ON COLUMN "core_file_new"."app_id" IS '业务线标识';

COMMENT ON COLUMN "core_file_new"."blob_id" IS '内容ID';

COMMENT ON COLUMN "core_file_new"."name" IS '原始文件名';

COMMENT ON COLUMN "core_file_new"."scene" IS '业务场景';

CREATE TABLE "core_file_upload_new" (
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

CREATE INDEX IF NOT EXISTS "idx_core_file_upload_status_expires_at_new" ON "core_file_upload_new" ("status","expires_at");

CREATE UNIQUE INDEX IF NOT EXISTS "uk_core_file_upload_file_id_new" ON "core_file_upload_new" ("file_id");

CREATE INDEX IF NOT EXISTS "idx_core_file_upload_deleted_at_new" ON "core_file_upload_new" ("deleted_at");

COMMENT ON COLUMN "core_file_upload_new"."app_id" IS '业务线标识';

COMMENT ON COLUMN "core_file_upload_new"."file_id" IS '结果文件ID(完成前为NULL)';

COMMENT ON COLUMN "core_file_upload_new"."mode" IS '上传模式';

COMMENT ON COLUMN "core_file_upload_new"."status" IS '任务状态';

COMMENT ON COLUMN "core_file_upload_new"."name" IS '原始文件名';

COMMENT ON COLUMN "core_file_upload_new"."scene" IS '业务场景';

COMMENT ON COLUMN "core_file_upload_new"."expected_hash" IS '预期内容哈希(可空)';

COMMENT ON COLUMN "core_file_upload_new"."expected_size" IS '预期字节数(可空,NULL未知,0空文件)';

COMMENT ON COLUMN "core_file_upload_new"."storage_uri" IS '候选对象地址';

COMMENT ON COLUMN "core_file_upload_new"."multipart_upload_id" IS '存储端分片会话ID';

COMMENT ON COLUMN "core_file_upload_new"."expires_at" IS '上传请求截止时间';

COMMENT ON COLUMN "core_file_upload_new"."completed_at" IS '成功提交时间(可空)';

-- ========== 2) 切换（回填 + 核对通过后再执行；请按事务边界自行拆分提交） ==========
-- ALTER TABLE core_file_blob RENAME TO core_file_blob_legacy;
-- ALTER TABLE core_file      RENAME TO core_file_legacy;
-- ALTER TABLE core_file_blob_new   RENAME TO core_file_blob;
-- ALTER TABLE core_file_new        RENAME TO core_file;
-- ALTER TABLE core_file_upload_new RENAME TO core_file_upload;
-- ALTER INDEX uk_core_file_blob_content_hash_new RENAME TO uk_core_file_blob_content_hash;
-- ALTER INDEX uk_core_file_blob_storage_uri_new  RENAME TO uk_core_file_blob_storage_uri;
-- ALTER INDEX idx_core_file_blob_id_new          RENAME TO idx_core_file_blob_id;
-- ALTER INDEX idx_core_file_deleted_at_new       RENAME TO idx_core_file_deleted_at;
-- ALTER INDEX uk_core_file_upload_file_id_new    RENAME TO uk_core_file_upload_file_id;
-- ALTER INDEX idx_core_file_upload_status_expires_at_new RENAME TO idx_core_file_upload_status_expires_at;
-- ALTER INDEX idx_core_file_upload_deleted_at_new RENAME TO idx_core_file_upload_deleted_at;

-- ========== 3) 回退（开放写入前发现异常时） ==========
-- ALTER TABLE core_file_blob RENAME TO core_file_blob_failed;
-- ALTER TABLE core_file      RENAME TO core_file_failed;
-- ALTER TABLE core_file_upload RENAME TO core_file_upload_failed;
-- ALTER TABLE core_file_blob_legacy RENAME TO core_file_blob;
-- ALTER TABLE core_file_legacy      RENAME TO core_file;
-- （若切换后又产生了增量写入，禁止直接覆盖：先停写保存增量，再制定回放/修复方案。）

COMMIT;
