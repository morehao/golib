package filestore

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 默认建表由 TestNewAutoMigrate 覆盖；这里验证 WithoutAutoMigrate 选项与显式入口。
func TestWithoutAutoMigrate_SkipsAutoMigrate(t *testing.T) {
	db := newTestDB(t)

	fs, err := New(db, nil, "test-bucket", WithoutAutoMigrate())
	require.NoError(t, err)
	require.NotNil(t, fs)
	require.False(t, db.Migrator().HasTable(&blobEntity{}), "WithoutAutoMigrate 后不应建表")
	require.False(t, db.Migrator().HasTable(&fileEntity{}))
	require.False(t, db.Migrator().HasTable(&uploadEntity{}))

	require.NoError(t, Migrate(db))
	require.True(t, db.Migrator().HasTable(&blobEntity{}))
	require.True(t, db.Migrator().HasTable(&fileEntity{}))
	require.True(t, db.Migrator().HasTable(&uploadEntity{}))

	require.Error(t, Migrate(nil))
}

// TestMigrate_Idempotent 目标三表已存在时重复 Migrate 幂等。
func TestMigrate_Idempotent(t *testing.T) {
	db := newTestDB(t)
	require.NoError(t, Migrate(db))
	require.NoError(t, Migrate(db))
	require.True(t, db.Migrator().HasTable(&blobEntity{}))
}

// TestMigrate_RefusesLegacyTwoTable 当前两表（旧结构）必须在任何 DDL 前拒绝启动。
func TestMigrate_RefusesLegacyTwoTable(t *testing.T) {
	db := newTestDB(t)
	require.NoError(t, db.Exec(`CREATE TABLE core_file_blob (
		id varchar(36) PRIMARY KEY, created_at datetime, updated_at datetime,
		app_id varchar(64) NOT NULL DEFAULT '', content_hash varchar(64) NOT NULL DEFAULT '',
		size bigint NOT NULL DEFAULT 0, storage_uri varchar(512) NOT NULL DEFAULT '')`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE core_file (
		id varchar(36) PRIMARY KEY, created_at datetime, updated_at datetime, deleted_at datetime,
		app_id varchar(64) NOT NULL DEFAULT '', blob_id varchar(36) NOT NULL DEFAULT '',
		multipart_upload_id varchar(128) NOT NULL DEFAULT '', name varchar(256) NOT NULL DEFAULT '',
		mime_type varchar(128) NOT NULL DEFAULT '', status varchar(32) NOT NULL DEFAULT 'uploading',
		scene varchar(64) NOT NULL DEFAULT '')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO core_file_blob (id, content_hash, size, storage_uri) VALUES ('b1','h',1,'file://x')`).Error)

	require.Error(t, Migrate(db), "旧两表结构必须拒绝启动")
	require.False(t, db.Migrator().HasTable(&uploadEntity{}), "拒绝前不得执行任何 DDL")
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM core_file_blob WHERE id = 'b1'`).Scan(&n).Error)
	require.EqualValues(t, 1, n, "旧库数据不得被自动迁移修改")
}

// TestMigrate_RefusesOldUploadTable 更早同名上传表（core_file_upload）结构必须拒绝启动。
func TestMigrate_RefusesOldUploadTable(t *testing.T) {
	db := newTestDB(t)
	require.NoError(t, db.Exec(`CREATE TABLE core_file (id varchar(36) PRIMARY KEY, content_hash varchar(64) NOT NULL DEFAULT '')`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE core_file_upload (id varchar(36) PRIMARY KEY, file_id varchar(36) NOT NULL DEFAULT '', upload_id varchar(128) NOT NULL DEFAULT '')`).Error)
	require.Error(t, Migrate(db))
}

// TestMigrate_RefusesMixed 混合结构（目标三表 + 残留旧列）必须拒绝启动。
func TestMigrate_RefusesMixed(t *testing.T) {
	db := newTestDB(t)
	require.NoError(t, Migrate(db))
	require.NoError(t, db.Exec(`ALTER TABLE core_file ADD COLUMN status varchar(32)`).Error)
	require.Error(t, Migrate(db), "混合结构必须拒绝启动")
}
