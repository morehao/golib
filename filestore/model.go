package filestore

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UploadStatus 上传任务状态机：uploading -> completing -> completed
//
//	uploading -> aborted  （主动取消）
//	uploading -> expired  （超时）
//	completing -> failed  （确认失败）
//
// 过期只终止任务，不能删除已登记的内容。
type UploadStatus string

const (
	UploadStatusUploading  UploadStatus = "uploading"
	UploadStatusCompleting UploadStatus = "completing"
	UploadStatusCompleted  UploadStatus = "completed"
	UploadStatusAborted    UploadStatus = "aborted"
	UploadStatusExpired    UploadStatus = "expired"
	UploadStatusFailed     UploadStatus = "failed"
)

// UploadMode 上传任务模式：分片上传或预签名直传。
type UploadMode string

const (
	UploadModeMultipart UploadMode = "multipart"
	UploadModePresigned UploadMode = "presigned"
)

// blobEntity 全局内容登记：只登记已完成、可读且校验通过的对象。
//
// 不再有 app_id：同一存储域内所有应用共享一份已登记内容，content_hash 全局唯一。
// 没有 UpdatedAt、没有软删除、也不注册 AppScope。
type blobEntity struct {
	gormdao.StringID
	CreatedAt   time.Time `gorm:"column:created_at;not null;autoCreateTime"`
	ContentHash string    `gorm:"column:content_hash;type:varchar(64);not null;uniqueIndex:uk_core_file_blob_content_hash;comment:内容哈希(SHA-256,全局唯一)"`
	Size        int64     `gorm:"column:size;not null;default:0;comment:实际字节数"`
	MimeType    string    `gorm:"column:mime_type;type:varchar(128);not null;default:'';comment:服务端识别的内容类型"`
	StorageURI  string    `gorm:"column:storage_uri;type:varchar(512);not null;uniqueIndex:uk_core_file_blob_storage_uri;comment:规范化后的存储地址(全局唯一)"`
}

func (blobEntity) TableName() string { return "core_file_blob" }

// fileEntity 业务引用：一次成功上传或授权复用产生一条记录。
//
// 保留 app_id 做业务引用与软删除；不再保存内容元数据（已上移到 Blob），
// 也没有 status / multipart_upload_id。有效记录均可读取。
type fileEntity struct {
	gormdao.BaseEntity
	// AppID 业务线判别列：由 gormdao 的 Create 回调自动注入，读/写均由回调按
	// ctx 中的 app 收敛（core_file 已注册 AppScope）。
	AppID  string `gorm:"column:app_id;type:varchar(64);not null;default:'';comment:业务线标识"`
	BlobID string `gorm:"column:blob_id;type:varchar(36);not null;default:'';index:idx_core_file_blob_id;comment:内容ID"`
	Name   string `gorm:"column:name;type:varchar(256);not null;default:'';comment:原始文件名"`
	Scene  string `gorm:"column:scene;type:varchar(64);not null;default:'';comment:业务场景"`
}

func (fileEntity) TableName() string { return "core_file" }

// uploadEntity 上传任务：只为分片上传和预签名直传创建任务。
// 同步上传和授权复用直接生成 File，不产生 Upload。
//
// file_id 在完成前为 NULL，完成后唯一指向结果 File。未完成任务可以有多个 NULL。
type uploadEntity struct {
	gormdao.BaseEntity
	AppID string `gorm:"column:app_id;type:varchar(64);not null;default:'';comment:业务线标识"`
	// FileID 完成后唯一指向结果 File；完成前为 NULL。
	FileID *string `gorm:"column:file_id;type:varchar(36);uniqueIndex:uk_core_file_upload_file_id;comment:结果文件ID(完成前为NULL)"`
	// Mode multipart 或 presigned。
	Mode UploadMode `gorm:"column:mode;type:varchar(32);not null;default:'';comment:上传模式"`
	// Status 任务状态，初始 uploading。
	Status UploadStatus `gorm:"column:status;type:varchar(32);not null;default:uploading;index:idx_core_file_upload_status_expires_at,priority:1;comment:任务状态"`
	Name   string       `gorm:"column:name;type:varchar(256);not null;default:'';comment:原始文件名"`
	Scene  string       `gorm:"column:scene;type:varchar(64);not null;default:'';comment:业务场景"`
	// ExpectedHash 可空，仅用于比对。
	ExpectedHash *string `gorm:"column:expected_hash;type:char(64);comment:预期内容哈希(可空)"`
	// ExpectedSize 可空；NULL 表示未知，0 表示空文件。
	ExpectedSize *int64 `gorm:"column:expected_size;type:bigint;comment:预期字节数(可空,NULL未知,0空文件)"`
	// StorageURI 候选对象地址，命中已有 Blob 时可与最终地址不同。
	StorageURI string `gorm:"column:storage_uri;type:varchar(512);not null;default:'';comment:候选对象地址"`
	// MultipartUploadID 存储端会话，仅分片上传使用。
	MultipartUploadID string `gorm:"column:multipart_upload_id;type:varchar(512);not null;default:'';comment:存储端分片会话ID"`
	// ExpiresAt 接受上传请求的截止时间。
	ExpiresAt time.Time `gorm:"column:expires_at;not null;index:idx_core_file_upload_status_expires_at,priority:2;comment:上传请求截止时间"`
	// CompletedAt 成功提交时间，可空。
	CompletedAt *time.Time `gorm:"column:completed_at;comment:成功提交时间(可空)"`
}

func (uploadEntity) TableName() string { return "core_file_upload" }

// blobCond Blob 查询条件。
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

// fileCond File 查询条件。
type fileCond struct {
	gormdao.BaseCond
	BlobID string
	Scene  string
}

func (c *fileCond) BuildCondition(db *gorm.DB, tableName string) {
	c.BaseCond.BuildCondition(db, tableName)
	if c.BlobID != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "blob_id"}, Value: c.BlobID})
	}
	if c.Scene != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "scene"}, Value: c.Scene})
	}
}

// uploadCond Upload 查询条件。
type uploadCond struct {
	gormdao.BaseCond
	Status UploadStatus
	Mode   UploadMode
	FileID string
}

func (c *uploadCond) BuildCondition(db *gorm.DB, tableName string) {
	c.BaseCond.BuildCondition(db, tableName)
	if c.Status != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "status"}, Value: c.Status})
	}
	if c.Mode != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "mode"}, Value: c.Mode})
	}
	if c.FileID != "" {
		db.Where(clause.Eq{Column: clause.Column{Table: tableName, Name: "file_id"}, Value: c.FileID})
	}
}
