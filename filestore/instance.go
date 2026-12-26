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

func FindByHash(ctx context.Context, contentHash string) (*File, bool, error) {
	return Default().FindByHash(ctx, contentHash)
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

func FindIDByStorageURI(ctx context.Context, storageURI string) (string, error) {
	return Default().FindIDByStorageURI(ctx, storageURI)
}

func CreateMultipartUpload(ctx context.Context, req CreateMultipartUploadRequest) (*File, error) {
	return Default().CreateMultipartUpload(ctx, req)
}

func PresignUploadPart(ctx context.Context, id string, partNum int32, opts ...PresignOption) (*storage.PresignedRequest, error) {
	return Default().PresignUploadPart(ctx, id, partNum, opts...)
}

func CompleteMultipartUpload(ctx context.Context, req CompleteMultipartUploadRequest) (*File, error) {
	return Default().CompleteMultipartUpload(ctx, req)
}

// ListParts 列出分片上传会话中已成功上传的分片。
func ListParts(ctx context.Context, id string, opts ...storage.ListPartsOption) (*storage.ListPartsOutput, error) {
	return Default().ListParts(ctx, id, opts...)
}

func AbortMultipartUpload(ctx context.Context, id string) error {
	return Default().AbortMultipartUpload(ctx, id)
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

// PresignPut 为自选 key 签发预签名 PUT URL（包级单例入口）。
func PresignPut(ctx context.Context, bucket, key string, opts ...PresignOption) (*storage.PresignedRequest, error) {
	return Default().PresignPut(ctx, bucket, key, opts...)
}

// RecordUploaded 用已在 storage 的对象登记一条 core_file（包级单例入口）。
func RecordUploaded(ctx context.Context, req RecordUploadedRequest) (*File, error) {
	return Default().RecordUploaded(ctx, req)
}

func ExistsByHash(ctx context.Context, hash string) (bool, error) {
	return Default().ExistsByHash(ctx, hash)
}

func UploadByHash(ctx context.Context, req UploadByHashRequest) (*File, bool, error) {
	return Default().UploadByHash(ctx, req)
}
