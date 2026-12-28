package filestore

import "errors"

var (
	// ErrUploadInProgress 上传任务正在被其他请求处理（并发 complete 的输家会拿到它）。
	ErrUploadInProgress = errors.New("filestore: upload in progress")
	ErrFileNotFound     = errors.New("filestore: file not found")
	// ErrUploadNotFound 上传任务不存在（含属于其他应用、被软删除的任务）。
	ErrUploadNotFound  = errors.New("filestore: upload not found")
	ErrUploadExpired   = errors.New("filestore: upload expired")
	ErrUploadNotActive = errors.New("filestore: upload not active")
	ErrInvalidArgument = errors.New("filestore: invalid argument")
	// ErrNotMultipartUpload 对非分片上传任务调用了分片专属操作。
	ErrNotMultipartUpload = errors.New("filestore: not a multipart upload")
	// ErrUploadModeMismatch 上传模式与接口不匹配（如对 presigned 任务调用分片签名）。
	ErrUploadModeMismatch = errors.New("filestore: upload mode mismatch")
	ErrHashMismatch       = errors.New("filestore: content hash mismatch")
	ErrSizeMismatch       = errors.New("filestore: size mismatch")
)
