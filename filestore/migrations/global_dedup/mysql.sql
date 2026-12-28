-- filestore 全局去重：目标三表（staging 名 *_new，避免与旧 core_file / core_file_blob 同名冲突）
-- 用法：停写并备份后执行「建 staging 表」-> 运行 Go 回填工具 -> 核对报告 -> 执行「切换」。
-- 旧表保留备查；本脚本不删除旧表。MySQL DDL 会隐式提交。

-- ========== 1) 建 staging 目标三表 ==========
CREATE TABLE `core_file_blob_new` (
  `id` varchar(36),
  `created_at` datetime(3) NOT NULL,
  `content_hash` varchar(64) NOT NULL COMMENT '内容哈希(SHA-256,全局唯一)',
  `size` bigint NOT NULL DEFAULT 0 COMMENT '实际字节数',
  `mime_type` varchar(128) NOT NULL DEFAULT '' COMMENT '服务端识别的内容类型',
  `storage_uri` varchar(512) NOT NULL COMMENT '规范化后的存储地址(全局唯一)',
  PRIMARY KEY (`id`),
  UNIQUE INDEX `uk_core_file_blob_content_hash_new` (`content_hash`),
  UNIQUE INDEX `uk_core_file_blob_storage_uri_new` (`storage_uri`)
);

CREATE TABLE `core_file_new` (
  `id` varchar(36),
  `created_at` datetime(3) NULL,
  `updated_at` datetime(3) NULL,
  `deleted_at` datetime(3) NULL,
  `app_id` varchar(64) NOT NULL DEFAULT '' COMMENT '业务线标识',
  `blob_id` varchar(36) NOT NULL DEFAULT '' COMMENT '内容ID',
  `name` varchar(256) NOT NULL DEFAULT '' COMMENT '原始文件名',
  `scene` varchar(64) NOT NULL DEFAULT '' COMMENT '业务场景',
  PRIMARY KEY (`id`),
  INDEX `idx_core_file_deleted_at_new` (`deleted_at`),
  INDEX `idx_core_file_blob_id_new` (`blob_id`)
);

CREATE TABLE `core_file_upload_new` (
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
  INDEX `idx_core_file_upload_deleted_at_new` (`deleted_at`),
  UNIQUE INDEX `uk_core_file_upload_file_id_new` (`file_id`),
  INDEX `idx_core_file_upload_status_expires_at_new` (`status`,`expires_at`)
);

-- ========== 2) 切换（回填 + 核对通过后再执行） ==========
-- RENAME TABLE core_file_blob TO core_file_blob_legacy,
--              core_file      TO core_file_legacy;
-- RENAME TABLE core_file_blob_new   TO core_file_blob,
--              core_file_new        TO core_file,
--              core_file_upload_new TO core_file_upload;
-- ALTER TABLE core_file_blob   RENAME INDEX uk_core_file_blob_content_hash_new TO uk_core_file_blob_content_hash;
-- ALTER TABLE core_file_blob   RENAME INDEX uk_core_file_blob_storage_uri_new  TO uk_core_file_blob_storage_uri;
-- ALTER TABLE core_file        RENAME INDEX idx_core_file_blob_id_new          TO idx_core_file_blob_id;
-- ALTER TABLE core_file        RENAME INDEX idx_core_file_deleted_at_new       TO idx_core_file_deleted_at;
-- ALTER TABLE core_file_upload RENAME INDEX uk_core_file_upload_file_id_new    TO uk_core_file_upload_file_id;
-- ALTER TABLE core_file_upload RENAME INDEX idx_core_file_upload_status_expires_at_new TO idx_core_file_upload_status_expires_at;
-- ALTER TABLE core_file_upload RENAME INDEX idx_core_file_upload_deleted_at_new TO idx_core_file_upload_deleted_at;

-- ========== 3) 回退（开放写入前发现异常时） ==========
-- RENAME TABLE core_file_blob TO core_file_blob_failed,
--              core_file      TO core_file_failed,
--              core_file_upload TO core_file_upload_failed;
-- RENAME TABLE core_file_blob_legacy TO core_file_blob,
--              core_file_legacy      TO core_file;
-- （若切换后又产生了增量写入，禁止直接覆盖：先停写保存增量，再制定回放/修复方案。）
