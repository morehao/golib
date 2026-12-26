package filestore

import (
	"fmt"

	"github.com/morehao/golib/internal/tablekit"
	"gorm.io/gorm"
)

// SchemaModels 返回本组件拥有的全部实体（Migrate 与文档 DDL 生成器共用这一份清单）。
func SchemaModels() []any { return []any{&blobEntity{}, &fileEntity{}} }

// Migrate 建表入口：创建 core_file_blob / core_file 及其索引（幂等）。
//
// New 默认就会调用它，因此常规接入不需要显式调用。这个导出入口留给两类场景：
//   - 共库发布流程用专用账号显式执行一次（配合服务侧的 WithoutAutoMigrate()）；
//   - 需要在建实例之外单独校验/补齐表结构时。
func Migrate(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("filestore.Migrate: db is required: %w", ErrInvalidArgument)
	}
	m := db.Migrator()
	files, blobs := m.HasTable("core_file"), m.HasTable("core_file_blob")
	mixed := files != blobs || m.HasTable("core_file_upload")
	if files && blobs {
		mixed = mixed || !m.HasColumn("core_file", "blob_id") || !m.HasColumn("core_file", "multipart_upload_id") ||
			m.HasColumn("core_file", "content_hash") || m.HasColumn("core_file", "file_id") || m.HasColumn("core_file", "upload_id") ||
			!m.HasColumn("core_file_blob", "content_hash")
	}
	if mixed {
		return fmt.Errorf("filestore.Migrate: legacy or mixed schema; migrate core_file and core_file_upload before startup")
	}
	return tablekit.Migrator{Component: "filestore", Models: SchemaModels()}.Migrate(db)
}
