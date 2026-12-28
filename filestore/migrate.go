package filestore

import (
	"fmt"

	"github.com/morehao/golib/internal/tablekit"
	"gorm.io/gorm"
)

// SchemaModels 返回本组件拥有的全部实体（Migrate 与文档 DDL 生成器共用这一份清单）。
func SchemaModels() []any { return []any{&blobEntity{}, &fileEntity{}, &uploadEntity{}} }

// Migrate 建表入口：创建 core_file_blob / core_file / core_file_upload 及其索引（幂等）。
//
// 启动保护：按列与索引识别空库、目标三表、当前两表、更早同名上传表和混合结构。
//   - 空库：建目标三表；
//   - 目标三表（结构完整）：幂等建表；
//   - 其余（旧结构或混合结构）：在任何 DDL 之前拒绝启动，提示走离线迁移。
func Migrate(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("filestore.Migrate: db is required: %w", ErrInvalidArgument)
	}
	m := db.Migrator()
	hasBlob := m.HasTable(blobEntity{}.TableName())
	hasFile := m.HasTable(fileEntity{}.TableName())
	hasUpload := m.HasTable(uploadEntity{}.TableName())

	// 空库：直接建目标三表。
	if !hasBlob && !hasFile && !hasUpload {
		return tablekit.Migrator{Component: "filestore", Models: SchemaModels()}.Migrate(db)
	}
	// 目标三表且结构完整：幂等建表（补齐缺失列/索引）。
	if hasBlob && hasFile && hasUpload && isTargetSchema(m) {
		return tablekit.Migrator{Component: "filestore", Models: SchemaModels()}.Migrate(db)
	}
	return fmt.Errorf("filestore.Migrate: legacy or mixed schema detected; run the offline migration before startup")
}

// isTargetSchema 在「三张表都存在」的前提下，按旧结构标记列识别是否目标结构。
// 出现旧结构的标记列即视为混合结构（拒绝启动）；否则视为目标结构，
// 允许 AutoMigrate 幂等补齐缺失列/索引（如升级新增列）。
func isTargetSchema(m gorm.Migrator) bool {
	legacy := []struct{ table, col string }{
		{"core_file_blob", "app_id"},
		{"core_file_blob", "updated_at"},
		{"core_file", "status"},
		{"core_file", "multipart_upload_id"},
		{"core_file", "mime_type"},
		{"core_file", "content_hash"},
	}
	for _, x := range legacy {
		if m.HasColumn(x.table, x.col) {
			return false
		}
	}
	// 目标结构签名：upload 表存在且具备 mode（分片/直传）——三表都在且无旧列时成立。
	return m.HasColumn("core_file_upload", "mode")
}
