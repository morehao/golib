package filestore

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 默认建表由 TestNewAutoMigrate 覆盖；这里验证 WithoutAutoMigrate 选项与显式入口。
func TestWithoutAutoMigrate_SkipsAutoMigrate(t *testing.T) {
	db := newTestDB(t)

	fs, err := New(db, &mockStorage{}, "test-bucket", WithoutAutoMigrate())
	require.NoError(t, err)
	require.NotNil(t, fs)
	require.False(t, db.Migrator().HasTable(&blobEntity{}), "WithoutAutoMigrate 后不应建表")
	require.False(t, db.Migrator().HasTable(&fileEntity{}))

	// 显式 Migrate 不受选项影响
	require.NoError(t, Migrate(db))
	require.True(t, db.Migrator().HasTable(&blobEntity{}))
	require.True(t, db.Migrator().HasTable(&fileEntity{}))

	// nil 安全
	require.Error(t, Migrate(nil))
}

func TestLegacySchemaCutover(t *testing.T) {
	db := newTestDB(t)
	m := db.Migrator()
	require.NoError(t, Migrate(db))
	require.NoError(t, Migrate(db))
	fs, err := New(db, &mockStorage{}, "bucket")
	require.NoError(t, err)
	file := seedUpload(t, fs, "legacy", "original", 8)
	// Recreate the previous layout with a real file and its content.
	require.NoError(t, m.RenameColumn("core_file", "blob_id", "file_id"))
	require.NoError(t, m.RenameColumn("core_file", "multipart_upload_id", "upload_id"))
	require.Error(t, Migrate(db))
	require.NoError(t, m.RenameTable("core_file", "core_file_upload"))
	require.NoError(t, m.RenameTable("core_file_blob", "core_file"))
	require.Error(t, Migrate(db))
	require.False(t, m.HasTable("core_file_blob"))
	require.NoError(t, m.RenameTable("core_file", "core_file_blob"))
	require.NoError(t, m.RenameTable("core_file_upload", "core_file"))
	require.NoError(t, m.RenameColumn("core_file", "file_id", "blob_id"))
	require.NoError(t, m.RenameColumn("core_file", "upload_id", "multipart_upload_id"))
	require.NoError(t, Migrate(db))
	got, err := fs.Get(testCtx(), file.ID)
	require.NoError(t, err)
	require.Equal(t, file.BlobID, got.BlobID)
	require.Equal(t, file.ContentHash, got.ContentHash)
}
