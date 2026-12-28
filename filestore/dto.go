package filestore

import (
	"io"
	"time"

	"github.com/morehao/golib/storage"
)

// File 业务文件：一次成功上传或授权复用的结果。
// 内容元数据（ContentHash/Size/MimeType/StorageURI）来自全局共享的 Blob。
type File struct {
	ID        string
	CreatedAt time.Time
	UpdatedAt time.Time
	BlobID    string
	Name      string
	Scene     string
	// 以下字段来自全局 Blob（只读内容元数据）。
	ContentHash string
	Size        int64
	MimeType    string
	StorageURI  string
}

// UploadTask 上传任务：分片上传或预签名直传跨请求使用。
// 业务只持有 Upload.ID 用于跨请求上传；StorageURI / MultipartUploadID 仅供内部流转。
type UploadTask struct {
	ID                string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	FileID            string
	Mode              UploadMode
	Status            UploadStatus
	Name              string
	Scene             string
	ExpectedHash      string
	ExpectedSize      *int64
	StorageURI        string
	MultipartUploadID string
	ExpiresAt         time.Time
	CompletedAt       *time.Time
}

// UploadRequest 同步上传入参。
//
// ContentHash、Size 为可选的预期值：即使声明哈希命中，服务端也要读取并校验实际内容。
// MimeType 仅作提示，服务端按内容识别 MIME。
type UploadRequest struct {
	ContentHash string
	Name        string
	Size        int64
	MimeType    string
	Reader      io.Reader
	Scene       string
}

// CreateUploadRequest 创建上传任务（分片上传 / 预签名直传）的入参。
type CreateUploadRequest struct {
	Mode         UploadMode
	Name         string
	Scene        string
	ExpectedHash string
	ExpectedSize *int64
}

// CompleteUploadRequest 完成上传任务的入参。
type CompleteUploadRequest struct {
	ID    string
	Parts []storage.PartInfo
}
