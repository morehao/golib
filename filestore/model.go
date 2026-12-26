package filestore

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FileStatus 上传状态机: uploading -> merging -> completed
//
//	\-> aborted
type FileStatus string

const (
	FileStatusUploading FileStatus = "uploading"
	FileStatusMerging   FileStatus = "merging"
	FileStatusCompleted FileStatus = "completed"
	FileStatusAborted   FileStatus = "aborted"
)

// blobEntity 物理文件的元数据记录，按 (app_id, content_hash) 去重。
//
// AppID 是业务线判别列，由 gormdao 的 Create 回调在写入前自动注入；唯一键
// uk_app_content_hash 把 app_id 作为前导列，使去重收敛到单个 app 内：
// 不同业务线的相同内容各存独立物理对象，**不跨 app 共享**（避免 A 业务线删除
// 对象时把 B 业务线仍在用的文件一并回收，也避免跨业务线可推断内容存在性）。
type blobEntity struct {
	gormdao.StringID
	CreatedAt   time.Time `gorm:"column:created_at;not null;autoCreateTime"`
	UpdatedAt   time.Time `gorm:"column:updated_at;not null;autoUpdateTime"`
	AppID       string    `gorm:"column:app_id;type:varchar(64);not null;default:'';uniqueIndex:uk_app_content_hash,priority:1;comment:业务线标识"`
	ContentHash string    `gorm:"column:content_hash;type:varchar(64);not null;default:'';uniqueIndex:uk_app_content_hash,priority:2;comment:内容哈希（app 内唯一）"`
	Size        int64     `gorm:"column:size;not null;default:0"`
	StorageURI  string    `gorm:"column:storage_uri;type:varchar(512);not null;default:''"`
}

func (blobEntity) TableName() string { return "core_file_blob" }

// fileEntity 一次上传行为的记录，只存跟"这次上传"相关的信息。
// 内容相关信息（哈希/大小/存储路径）不冗余存储，需要时按 BlobID 查 File 表。
type fileEntity struct {
	gormdao.BaseEntity
	// AppID 业务线判别列：由 gormdao 的 Create 回调自动注入，读/写均由回调按
	// ctx 中的 app 收敛（core_file 已注册 RegisterTenantScope）。
	AppID             string     `gorm:"column:app_id;type:varchar(64);not null;default:'';comment:业务线标识"`
	BlobID            string     `gorm:"column:blob_id;type:varchar(36);not null;default:'';index"`
	MultipartUploadID string     `gorm:"column:multipart_upload_id;type:varchar(128);not null;default:'';index"`
	Name              string     `gorm:"column:name;type:varchar(256);not null;default:''"`
	MimeType          string     `gorm:"column:mime_type;type:varchar(128);not null;default:''"`
	Status            FileStatus `gorm:"column:status;type:varchar(32);not null;default:uploading;index"`
	Scene             string     `gorm:"column:scene;type:varchar(64);not null;default:'';index"`
}

func (fileEntity) TableName() string { return "core_file" }

type blobCond struct {
	gormdao.BaseCond
	ContentHash string
	StorageURI  string
}

func (c *blobCond) BuildCondition(db *gorm.DB, tableName string) {
	c.BaseCond.BuildCondition(db, tableName)
	if c.ContentHash != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "content_hash"}, Value: c.ContentHash})
	}
	if c.StorageURI != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "storage_uri"}, Value: c.StorageURI})
	}
}

type fileCond struct {
	gormdao.BaseCond
	BlobID            string
	MultipartUploadID string
	Status            FileStatus
}

func (c *fileCond) BuildCondition(db *gorm.DB, tableName string) {
	c.BaseCond.BuildCondition(db, tableName)
	if c.BlobID != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "blob_id"}, Value: c.BlobID})
	}
	if c.MultipartUploadID != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "multipart_upload_id"}, Value: c.MultipartUploadID})
	}
	if c.Status != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "status"}, Value: c.Status})
	}
}
