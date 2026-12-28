package filestore

import (
	"context"
	"io"
	"sync"
	"time"

	"github.com/morehao/golib/storage"
	"gorm.io/gorm"
)

var (
	defaultFS *Store
	once      sync.Once
)

// Init 初始化包级单例 Store。重复调用是幂等的（仅首次生效）。
// 初始化失败会 panic，需保证在业务启动阶段调用。
func Init(db *gorm.DB, st storage.Storage, bucket string, opts ...StoreOption) {
	once.Do(func() {
		fs, err := New(db, st, bucket, opts...)
		if err != nil {
			panic("init filestore failed: " + err.Error())
		}
		defaultFS = fs
	})
}

// Default 返回包级单例 Store，未调用 Init 时 panic。
func Default() *Store {
	if defaultFS == nil {
		panic("filestore: not initialized, call Init first")
	}
	return defaultFS
}

func GetExpiry() time.Duration {
	return Default().GetExpiry()
}

func SignSecret() string {
	return Default().SignSecret()
}

func IsLocal() bool {
	return Default().IsLocal()
}

func Open(ctx context.Context, id string) (io.ReadCloser, *File, error) {
	return Default().Open(ctx, id)
}

func Upload(ctx context.Context, req UploadRequest) (*File, error) {
	return Default().Upload(ctx, req)
}

func MaxUploadBytes() int64 {
	return Default().MaxUploadBytes()
}

func Get(ctx context.Context, id string) (*File, error) {
	return Default().Get(ctx, id)
}

func PresignGet(ctx context.Context, id string, opts ...PresignOption) (*storage.PresignedRequest, error) {
	return Default().PresignGet(ctx, id, opts...)
}

func Delete(ctx context.Context, id string) error {
	return Default().Delete(ctx, id)
}

func Reuse(ctx context.Context, sourceFileID, name, scene string) (*File, error) {
	return Default().Reuse(ctx, sourceFileID, name, scene)
}

func CreateUpload(ctx context.Context, req CreateUploadRequest) (*UploadTask, error) {
	return Default().CreateUpload(ctx, req)
}

func GetUpload(ctx context.Context, id string) (*UploadTask, error) {
	return Default().GetUpload(ctx, id)
}

func PresignPut(ctx context.Context, uploadID string, opts ...PresignOption) (*storage.PresignedRequest, error) {
	return Default().PresignPut(ctx, uploadID, opts...)
}

func PresignUploadPart(ctx context.Context, uploadID string, partNum int32, opts ...PresignOption) (*storage.PresignedRequest, error) {
	return Default().PresignUploadPart(ctx, uploadID, partNum, opts...)
}

func ListParts(ctx context.Context, uploadID string, opts ...storage.ListPartsOption) (*storage.ListPartsOutput, error) {
	return Default().ListParts(ctx, uploadID, opts...)
}

func CompleteUpload(ctx context.Context, req CompleteUploadRequest) (*File, error) {
	return Default().CompleteUpload(ctx, req)
}

func AbortUpload(ctx context.Context, uploadID string) error {
	return Default().AbortUpload(ctx, uploadID)
}

func HandlePresignedPut(ctx context.Context, bucket, key string, body io.Reader, contentType string) (*storage.PutObjectResult, error) {
	return Default().HandlePresignedPut(ctx, bucket, key, body, contentType)
}

// HandlePresignedUploadPart 处理预签名分片 PUT：body 作为分片流式写入。
func HandlePresignedUploadPart(ctx context.Context, bucket, key, uploadID string, partNumber int32, body io.Reader) (*storage.PartInfo, error) {
	return Default().HandlePresignedUploadPart(ctx, bucket, key, uploadID, partNumber, body)
}

func HandlePresignedGet(ctx context.Context, bucket, key string) (*storage.GetObjectResult, error) {
	return Default().HandlePresignedGet(ctx, bucket, key)
}
