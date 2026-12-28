package filestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/dbaccess/gormplugin"
	"github.com/morehao/golib/gutil"
	"github.com/morehao/golib/storage"
	"gorm.io/gorm"
)

// objectKeyPrefix 服务端生成的对象 key 前缀。
const objectKeyPrefix = "files/"

type Store struct {
	blobDAO        *gormdao.Dao[blobEntity, []blobEntity, string]
	fileDAO        *gormdao.Dao[fileEntity, []fileEntity, string]
	uploadDAO      *gormdao.Dao[uploadEntity, []uploadEntity, string]
	st             storage.Storage
	bucket         string
	signSecret     string
	maxUploadBytes int64
	// appScope 表示是否启用了按 app（业务线）的数据隔离（WithAppScope opt-in）。
	// 只有 core_file / core_file_upload 注册 AppScope；core_file_blob 全局共享。
	appScope bool
}

// New 创建文件存储组件。
//
// 默认**自动建表**（幂等）；需要自己掌控 DDL（共库统一流程，或运行时账号无 DDL 权限）
// 时传 WithoutAutoMigrate() 关掉隐式建表，并由外部流程先调一次 Migrate。
func New(db *gorm.DB, st storage.Storage, bucket string, opts ...StoreOption) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("filestore.New: db is required: %w", ErrInvalidArgument)
	}
	o := defaultStoreOptions()
	for _, fn := range opts {
		fn(&o)
	}
	maxUploadBytes := o.maxUploadBytes
	if maxUploadBytes == 0 {
		maxUploadBytes = defaultMaxUploadBytes
	}

	if o.autoMigrate {
		if err := Migrate(db); err != nil {
			return nil, fmt.Errorf("filestore.New: auto-migrate: %w", err)
		}
	}

	getDB := gormplugin.TenantGetter(db)
	// app 隔离由调用方 opt-in：仅当传了 WithAppScope() 才注册租户回调。
	// 只有 core_file / core_file_upload 受控；core_file_blob 是全局共享内容，不注册。
	if o.appScope {
		if err := gormplugin.EnableAppScope(db, fileEntity{}.TableName(), uploadEntity{}.TableName()); err != nil {
			return nil, fmt.Errorf("filestore.New: register tenant scope: %w", err)
		}
	}
	return &Store{
		blobDAO:        gormdao.NewDao[blobEntity, []blobEntity, string](blobEntity{}.TableName(), "filestore.blob", getDB, gormdao.WithoutSoftDelete()),
		fileDAO:        gormdao.NewDao[fileEntity, []fileEntity, string](fileEntity{}.TableName(), "filestore.file", getDB),
		uploadDAO:      gormdao.NewDao[uploadEntity, []uploadEntity, string](uploadEntity{}.TableName(), "filestore.upload", getDB),
		st:             st,
		bucket:         bucket,
		signSecret:     o.signSecret,
		maxUploadBytes: maxUploadBytes,
		appScope:       o.appScope,
	}, nil
}

// MaxUploadBytes 返回单次上传允许的最大字节数，<=0 表示不限制。
func (s *Store) MaxUploadBytes() int64 {
	return s.maxUploadBytes
}

func (s *Store) GetExpiry() time.Duration {
	return defaultPresignExpiry
}

func (s *Store) SignSecret() string {
	return s.signSecret
}

func (s *Store) IsLocal() bool {
	return s.st.PathBuilder().Build(s.bucket, "").IsLocal()
}

// PathBuilder 暴露底层驱动的路径渲染器，供 HTTP 层把 bucket/key 渲染为对外 URI。
func (s *Store) PathBuilder() storage.PathBuilder {
	return s.st.PathBuilder()
}

func (s *Store) buildStorageURI(storagePath string) string {
	return s.st.PathBuilder().Build(s.bucket, storagePath).URI()
}

func (s *Store) parseStorageURI(uri string) (scheme, bucket, key string, err error) {
	if uri == "" {
		return "", s.bucket, "", fmt.Errorf("%w: storage_uri is empty", ErrFileNotFound)
	}
	scheme, bucket, key, err = storage.ParseURI(uri)
	if err != nil {
		return "", "", "", err
	}
	if bucket == "" {
		bucket = s.bucket
	}
	return scheme, bucket, key, nil
}

// newObjectKey 生成服务端全局唯一的对象 key（不含应用目录）。
// 客户端无法影响其取值，因此不存在"指定 key 覆盖他人对象"的越权面。
func (s *Store) newObjectKey() (string, error) {
	id := gutil.GenUUID()
	if len(id) < 2 {
		return "", fmt.Errorf("filestore.newObjectKey: generated id too short: %q", id)
	}
	return objectKeyPrefix + id[:2] + "/" + id, nil
}

// requireApp 按是否启用 app 隔离决定要不要强制 ctx 带 app。
func (s *Store) requireApp(ctx context.Context) (string, error) {
	if !s.appScope {
		return "", nil
	}
	app, ok := gormplugin.AppFrom(ctx)
	if !ok {
		return "", gormplugin.ErrAppMissing
	}
	return app, nil
}

func (s *Store) fillFile(ctx context.Context, rec *fileEntity) (*File, error) {
	var blob *blobEntity
	if rec.BlobID != "" {
		var err error
		blob, err = s.blobDAO.GetByID(ctx, rec.BlobID)
		if err != nil {
			return nil, err
		}
		if blob == nil {
			return nil, fmt.Errorf("%w: blob_id=%s", ErrFileNotFound, rec.BlobID)
		}
	}
	return fileFromBlob(rec, blob), nil
}

func fileFromBlob(rec *fileEntity, b *blobEntity) *File {
	out := &File{
		ID:        rec.ID,
		CreatedAt: rec.CreatedAt,
		UpdatedAt: rec.UpdatedAt,
		BlobID:    rec.BlobID,
		Name:      rec.Name,
		Scene:     rec.Scene,
	}
	if b != nil {
		out.ContentHash = b.ContentHash
		out.Size = b.Size
		out.MimeType = b.MimeType
		out.StorageURI = b.StorageURI
	}
	return out
}

func uploadFromEntity(u *uploadEntity) *UploadTask {
	out := &UploadTask{
		ID:                u.ID,
		CreatedAt:         u.CreatedAt,
		UpdatedAt:         u.UpdatedAt,
		Mode:              u.Mode,
		Status:            u.Status,
		Name:              u.Name,
		Scene:             u.Scene,
		StorageURI:        u.StorageURI,
		MultipartUploadID: u.MultipartUploadID,
		ExpiresAt:         u.ExpiresAt,
		CompletedAt:       u.CompletedAt,
		ExpectedSize:      u.ExpectedSize,
	}
	if u.FileID != nil {
		out.FileID = *u.FileID
	}
	if u.ExpectedHash != nil {
		out.ExpectedHash = *u.ExpectedHash
	}
	return out
}

func (s *Store) Open(ctx context.Context, id string) (io.ReadCloser, *File, error) {
	detail, err := s.Get(ctx, id)
	if err != nil {
		return nil, nil, fmt.Errorf("filestore.Open: %w", err)
	}

	_, bucket, key, err := s.parseStorageURI(detail.StorageURI)
	if err != nil {
		return nil, nil, fmt.Errorf("filestore.Open: %w", err)
	}

	result, err := s.st.GetObject(ctx, bucket, key)
	if err != nil {
		return nil, nil, fmt.Errorf("filestore.Open: get object: %w", err)
	}

	return result.Body, detail, nil
}

func (s *Store) Get(ctx context.Context, id string) (*File, error) {
	rec, err := s.fileDAO.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("filestore.Get: %w", err)
	}
	if rec == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrFileNotFound, id)
	}
	return s.fillFile(ctx, rec)
}

func (s *Store) PresignGet(ctx context.Context, id string, opts ...PresignOption) (*storage.PresignedRequest, error) {
	detail, err := s.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignGet: %w", err)
	}

	_, bucket, key, err := s.parseStorageURI(detail.StorageURI)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignGet: %w", err)
	}

	expires := applyPresignOptions(opts...)
	presigned, err := s.st.PresignGetObject(ctx, bucket, key, expires)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignGet: %w", err)
	}
	return s.applyPresignAppBound(ctx, presigned)
}

// hashSniffReader 边读边算 SHA-256、累计字节数，并保留开头最多 512 字节供内容类型识别。
type hashSniffReader struct {
	r      io.Reader
	hash   hash.Hash
	n      int64
	sniff  []byte
	maxLen int
}

func (h *hashSniffReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if n > 0 {
		_, _ = h.hash.Write(p[:n])
		h.n += int64(n)
		if len(h.sniff) < h.maxLen {
			need := h.maxLen - len(h.sniff)
			if n < need {
				need = n
			}
			h.sniff = append(h.sniff, p[:need]...)
		}
	}
	return n, err
}

// detectMimeType 由内容识别 MIME，未知用 application/octet-stream。
func detectMimeType(sniff []byte, size int64) string {
	if size == 0 {
		return "application/octet-stream"
	}
	return http.DetectContentType(sniff)
}

// Upload 同步上传：边写边计算 SHA-256、实际大小和内容类型，校验通过后登记 Blob 并创建 File。
//
// ContentHash / Size 只是可选的预期值；即使声明哈希命中，也读取并验证实际内容。
// 上传失败或校验不符不创建 File。
func (s *Store) Upload(ctx context.Context, req UploadRequest) (*File, error) {
	if req.Reader == nil {
		return nil, fmt.Errorf("%w: reader is required", ErrInvalidArgument)
	}
	if req.ContentHash != "" {
		if len(req.ContentHash) != 64 || !isHex(req.ContentHash) {
			return nil, fmt.Errorf("%w: content_hash must be a 64-char hex SHA-256", ErrInvalidArgument)
		}
	}
	if _, appErr := s.requireApp(ctx); appErr != nil {
		return nil, fmt.Errorf("filestore.Upload: %w", appErr)
	}
	key, err := s.newObjectKey()
	if err != nil {
		return nil, fmt.Errorf("filestore.Upload: %w", err)
	}

	hs := &hashSniffReader{r: req.Reader, hash: sha256.New(), maxLen: 512}
	if _, err := s.st.PutObject(ctx, s.bucket, key, hs); err != nil {
		return nil, fmt.Errorf("filestore.Upload: put object: %w", err)
	}
	actualHash := hex.EncodeToString(hs.hash.Sum(nil))
	size := hs.n
	mimeType := detectMimeType(hs.sniff, size)

	if req.ContentHash != "" && !strings.EqualFold(req.ContentHash, actualHash) {
		return nil, fmt.Errorf("filestore.Upload: %w: content_hash does not match uploaded content", ErrHashMismatch)
	}
	if req.Size > 0 && req.Size != size {
		return nil, fmt.Errorf("filestore.Upload: %w: size does not match uploaded content", ErrSizeMismatch)
	}

	return s.registerBlobAndFile(ctx, blobSpec{
		ContentHash: actualHash,
		Size:        size,
		MimeType:    mimeType,
		StorageURI:  s.buildStorageURI(key),
	}, req.Name, req.Scene)
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// Reuse 以已授权 sourceFileID 创建一条新的 File 引用（不产生新对象）。
//
// 调用方必须已完成对源文件的读取授权：fileDAO 读会按 app 收敛，
// 看不到其他应用的 File。命中已有 Blob，复用其 URI，不覆盖已有 MIME。
func (s *Store) Reuse(ctx context.Context, sourceFileID, name, scene string) (*File, error) {
	source, err := s.fileDAO.GetByID(ctx, sourceFileID)
	if err != nil {
		return nil, fmt.Errorf("filestore.Reuse: %w", err)
	}
	if source == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrFileNotFound, sourceFileID)
	}
	blob, err := s.blobDAO.GetByID(ctx, source.BlobID)
	if err != nil {
		return nil, fmt.Errorf("filestore.Reuse: %w", err)
	}
	if blob == nil {
		return nil, fmt.Errorf("%w: blob_id=%s", ErrFileNotFound, source.BlobID)
	}
	rec := &fileEntity{BlobID: source.BlobID, Name: name, Scene: scene}
	if err := s.fileDAO.Insert(ctx, rec); err != nil {
		return nil, fmt.Errorf("filestore.Reuse: %w", err)
	}
	return fileFromBlob(rec, blob), nil
}

// Delete 仅按当前应用软删除 File。不锁 Blob、不统计引用、不调用存储端删除。
func (s *Store) Delete(ctx context.Context, id string) error {
	rec, err := s.fileDAO.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if rec == nil {
		return ErrFileNotFound
	}
	return s.fileDAO.Delete(ctx, id, "")
}
