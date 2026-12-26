package filestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/dbaccess/gormplugin"
	"github.com/morehao/golib/gutil"
	"github.com/morehao/golib/storage"
	"gorm.io/gorm"
)

// objectKeyPrefix 服务端生成的对象 key 前缀。所有由服务端命名的对象都落在该前缀下，
// 便于按前缀做生命周期与清理策略。
const objectKeyPrefix = "files/"

type Store struct {
	blobDAO        *gormdao.Dao[blobEntity, []blobEntity, string]
	fileDAO        *gormdao.Dao[fileEntity, []fileEntity, string]
	st             storage.Storage
	bucket         string
	signSecret     string
	maxUploadBytes int64
	// appScope 表示是否启用了按 app（业务线）的数据隔离（WithAppScope opt-in）。
	// 开启时 object key 带 files/<app>/ 段、预签名 token 绑 app、且要求 ctx 有 app；
	// 默认关闭，退回原单租户行为（files/<id[:2]>/<id>、不绑 app、无 app 也可用）。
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
	// 未注册时 core_file_blob / core_file 的读/写不做 app 收敛、Create 不补
	// app_id（app_id 恒为 ''），退回单租户行为——无 app 上下文亦可正常使用。
	if o.appScope {
		// 注册租户隔离回调（幂等）：core_file_blob / core_file 的读/写会自动按
		// ctx 中的 app 收敛；ctx 缺 app 时 fail-closed 返回 ErrAppMissing，避免跨
		// 业务线读写。两表由装配层一次性传入，共享同一份回调配置。
		if err := gormplugin.EnableAppScope(db, blobEntity{}.TableName(), fileEntity{}.TableName()); err != nil {
			return nil, fmt.Errorf("filestore.New: register tenant scope: %w", err)
		}
	}
	return &Store{
		blobDAO:        gormdao.NewDao[blobEntity, []blobEntity, string](blobEntity{}.TableName(), "filestore.blob", getDB, gormdao.WithoutSoftDelete()),
		fileDAO:        gormdao.NewDao[fileEntity, []fileEntity, string](fileEntity{}.TableName(), "filestore.file", getDB),
		st:             st,
		bucket:         bucket,
		signSecret:     o.signSecret,
		maxUploadBytes: maxUploadBytes,
		appScope:       o.appScope,
	}, nil
}

// MaxUploadBytes 返回单次上传允许的最大字节数，<=0 表示不限制。
// HTTP 层据此给请求体加上限，避免无边界地占用内存与磁盘。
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
// 对象元数据（ObjectInfo）不再携带路径，URI 渲染统一由 PathBuilder 负责。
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

// newObjectKey 生成服务端对象 key。客户端无法影响其取值，因此不存在"指定 key
// 覆盖他人对象"的越权面。按 ID 前两位分目录，避免单一前缀下对象过度集中。
//
// 落点按 appScope 分支：
//   - appScope 开：files/<app>/<id[:2]>/<id>，app 是业务线目录段，不同 app 的物理
//     对象落在各自前缀下，便于按前缀做生命周期/清理策略，也与"去重不跨 app 共享"
//     的决策保持一致；
//   - appScope 关：files/<id[:2]>/<id>，无 app 段，退回原单租户行为（app 被忽略）。
func (s *Store) newObjectKey(app string) (string, error) {
	id := gutil.GenUUID()
	if len(id) < 2 {
		return "", fmt.Errorf("filestore.newObjectKey: generated id too short: %q", id)
	}
	if s.appScope {
		return objectKeyPrefix + app + "/" + id[:2] + "/" + id, nil
	}
	return objectKeyPrefix + id[:2] + "/" + id, nil
}

// requireApp 按是否启用 app 隔离决定要不要强制 ctx 带 app：
//
//   - appScope 关：不需要 app，直接返回空串、nil——单租户语义下上传/查询都不依赖
//     ctx 中的 app；
//   - appScope 开：从 ctx 取出业务线标识。filestore 的所有写路径都会触达受租户隔离
//     的表（core_file_blob / core_file），缺失 app 时写入必被 gormdao 回调
//     fail-closed 拒绝；这里提前取出是为了给 newObjectKey 提供 app 目录段，并在
//     触达存储（产生物理对象）之前就给出明确错误，避免先写对象再回滚。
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

func (s *Store) fillFile(ctx context.Context, upload *fileEntity) (*File, error) {
	var blob *blobEntity
	if upload.BlobID != "" {
		var err error
		blob, err = s.blobDAO.GetByID(ctx, upload.BlobID)
		if err != nil {
			return nil, err
		}
		if blob == nil {
			return nil, fmt.Errorf("%w: blob_id=%s", ErrFileNotFound, upload.BlobID)
		}
	}
	return fileFromBlob(upload, blob), nil
}

func fileFromBlob(upload *fileEntity, fh *blobEntity) *File {
	detail := &File{
		ID:                upload.ID,
		CreatedAt:         upload.CreatedAt,
		UpdatedAt:         upload.UpdatedAt,
		BlobID:            upload.BlobID,
		MultipartUploadID: upload.MultipartUploadID,
		Name:              upload.Name,
		MimeType:          upload.MimeType,
		Status:            upload.Status,
		Scene:             upload.Scene,
	}
	if fh == nil {
		return detail
	}
	detail.ContentHash = fh.ContentHash
	detail.Size = fh.Size
	detail.StorageURI = fh.StorageURI
	return detail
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

func (s *Store) Upload(ctx context.Context, req UploadRequest) (*File, error) {
	if req.ContentHash == "" || req.Reader == nil {
		return nil, fmt.Errorf("%w: content_hash and reader are required", ErrInvalidArgument)
	}

	meta := UploadByHashRequest{ContentHash: req.ContentHash, Name: req.Name, MimeType: req.MimeType, Scene: req.Scene, Size: req.Size}
	if f, err := s.attach(ctx, meta, "", attachExisting); err != nil || f != nil {
		return f, err
	}
	// 对象 key 完全由服务端生成，客户端无法指定落点。app 从 ctx 取，
	// 既用于 key 的业务线目录段，也提前对"缺 app"fail-closed。
	app, appErr := s.requireApp(ctx)
	if appErr != nil {
		return nil, fmt.Errorf("filestore.Upload: %w", appErr)
	}
	key, keyErr := s.newObjectKey(app)
	if keyErr != nil {
		return nil, fmt.Errorf("filestore.Upload: %w", keyErr)
	}

	// 边写边计数与哈希：S3 的 PutObject 响应不返回权威 Size（仅 S3 Express 追加
	// 场景才有值），因此落库大小以驱动实际消费的字节数为准；driver 未消费 reader
	// （如测试 mock）时退回调用方声明值。
	hasher := sha256.New()
	counter := &countingReader{r: io.TeeReader(req.Reader, hasher)}
	var putOpts []storage.PutOption
	if req.MimeType != "" {
		putOpts = append(putOpts, storage.WithContentType(req.MimeType))
	}
	if _, err := s.st.PutObject(ctx, s.bucket, key, counter, putOpts...); err != nil {
		return nil, fmt.Errorf("filestore.Upload: put object: %w", err)
	}
	size := counter.n
	if size == 0 {
		size = req.Size
	}

	// 声明的 content_hash 形如 SHA256 时必须与实测一致：否则客户端可以拿假哈希
	// 污染去重表（把自己的内容登记成他人哈希，后续同哈希请求会拿到错误内容）。
	// reader 未被驱动消费时无法实测，跳过校验（此时 counter.n == 0）。
	if counter.n > 0 {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if hashErr := validateDeclaredHash(req.ContentHash, actual); hashErr != nil {
			_ = s.st.DeleteObject(ctx, s.bucket, key)
			return nil, fmt.Errorf("filestore.Upload: %w", hashErr)
		}
	}

	meta.Size = size
	f, err := s.attach(ctx, meta, key, attachUploaded)
	if err == nil && f.StorageURI != s.buildStorageURI(key) {
		_ = s.st.DeleteObject(ctx, s.bucket, key)
	}
	return f, err
}

func (s *Store) Get(ctx context.Context, id string) (*File, error) {
	upload, err := s.fileDAO.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("filestore.Get: %w", err)
	}
	if upload == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrFileNotFound, id)
	}
	return s.fillFile(ctx, upload)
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
	// token 绑 app：在驱动返回的 URL 上附加 app 绑定签名，消费端按 ctx app 校验，
	// 防跨 app 转发该 URL 越权读取（无 app 上下文时原样返回）。
	return s.applyPresignAppBound(ctx, presigned)
}

// countingReader 统计底层 reader 被实际消费的字节数。
// 用于在服务端代理上传路径上得到权威的对象大小（不采信 driver 的 PutObject 响应）。
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// validateDeclaredHash 校验客户端声明的 ContentHash。
//
// ContentHash 只作为去重键参与索引，历史实现允许任意字符串（如测试用的 "custom-fp"），
// 因此这里只做「看起来像 SHA256」时的强校验：当声明值形如 64 位十六进制时，必须与
// 服务端流式计算出的 SHA256 一致，避免内容被写坏后仍以他人哈希登记。
func validateDeclaredHash(declared, actual string) error {
	if len(declared) != 64 || !isHex(declared) {
		return nil
	}
	if !strings.EqualFold(declared, actual) {
		return fmt.Errorf("%w: content_hash does not match uploaded content", ErrHashMismatch)
	}
	return nil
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

func (s *Store) FindIDByStorageURI(ctx context.Context, storageURI string) (string, error) {
	if storageURI == "" {
		return "", ErrInvalidArgument
	}
	fh, err := s.blobDAO.GetByCond(ctx, &blobCond{StorageURI: storageURI})
	if err != nil {
		return "", fmt.Errorf("filestore.FindIDByStorageURI: %w", err)
	}
	if fh == nil {
		return "", fmt.Errorf("%w: storage_uri=%s", ErrFileNotFound, storageURI)
	}

	rec, err := s.latestCompleted(ctx, fh.ID)
	if err != nil {
		return "", fmt.Errorf("filestore.FindIDByStorageURI: %w", err)
	}
	if rec == nil {
		return "", fmt.Errorf("%w: blob_id=%s from storage_uri=%s", ErrFileNotFound, fh.ID, storageURI)
	}
	return rec.ID, nil
}

// CreateMultipartUpload reserves a blob and starts a storage session.
func (s *Store) CreateMultipartUpload(ctx context.Context, req CreateMultipartUploadRequest) (*File, error) {
	if req.ContentHash == "" {
		return nil, fmt.Errorf("%w: content_hash is required", ErrInvalidArgument)
	}
	if req.Size <= 0 {
		return nil, fmt.Errorf("%w: size must be positive", ErrInvalidArgument)
	}

	app, appErr := s.requireApp(ctx)
	if appErr != nil {
		return nil, fmt.Errorf("filestore.CreateMultipartUpload: %w", appErr)
	}
	key, err := s.newObjectKey(app)
	if err != nil {
		return nil, fmt.Errorf("filestore.CreateMultipartUpload: %w", err)
	}

	return s.attach(ctx, UploadByHashRequest{ContentHash: req.ContentHash, Name: req.Name, MimeType: req.MimeType, Scene: req.Scene, Size: req.Size}, key, attachMultipart)
}

func (s *Store) PresignUploadPart(ctx context.Context, id string, partNum int32, opts ...PresignOption) (*storage.PresignedRequest, error) {
	detail, err := s.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignUploadPart: %w", err)
	}
	if detail.MultipartUploadID == "" {
		return nil, fmt.Errorf("%w: id=%s", ErrNotMultipartUpload, id)
	}
	if partNum <= 0 {
		return nil, fmt.Errorf("%w: part_number must be positive", ErrInvalidArgument)
	}

	_, bucket, key, err := s.parseStorageURI(detail.StorageURI)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignUploadPart: %w", err)
	}

	expires := applyPresignOptions(opts...)
	// 分片 URL 必须落在该次分片会话上：把 upload_id 与 part_number 交给 driver
	// 一起签发（S3 后端签 UploadPart，local 后端把二者写进 token）。
	// 返回的 PresignedRequest 含签名覆盖的 Headers，HTTP 层必须原样透传给前端。
	presigned, err := s.st.PresignUploadPartObject(ctx, storage.MultipartRef{
		Bucket:   bucket,
		Key:      key,
		UploadID: detail.MultipartUploadID,
	}, partNum, expires)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignUploadPart: presign: %w", err)
	}
	// token 绑 app：分片 URL 同样绑定 app，防止跨 app 转发分片上传覆盖他人对象。
	return s.applyPresignAppBound(ctx, presigned)
}

// withSession serializes completion and cancellation with blob reuse and deletion.
func (s *Store) withSession(ctx context.Context, id string, fn func(*Store, *blobEntity, storage.MultipartRef) error) error {
	f, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if f.MultipartUploadID == "" {
		return ErrNotMultipartUpload
	}
	return s.withBlob(ctx, "id", f.BlobID, func(t *Store, b *blobEntity) error {
		if b == nil {
			return ErrFileNotFound
		}
		rec, err := t.fileDAO.GetByID(ctx, id)
		if err != nil {
			return err
		}
		if rec == nil {
			return ErrFileNotFound
		}
		if rec.Status != FileStatusUploading || rec.MultipartUploadID == "" || rec.BlobID != b.ID {
			return ErrNotMultipartUpload
		}
		_, bucket, key, err := s.parseStorageURI(b.StorageURI)
		if err != nil {
			return err
		}
		return fn(t, b, storage.MultipartRef{Bucket: bucket, Key: key, UploadID: rec.MultipartUploadID})
	})
}

func (s *Store) CompleteMultipartUpload(ctx context.Context, req CompleteMultipartUploadRequest) (*File, error) {
	var file *File
	var invalid *blobEntity
	err := s.withSession(ctx, req.ID, func(t *Store, b *blobEntity, ref storage.MultipartRef) error {
		if err := t.fileDAO.UpdateMap(ctx, req.ID, map[string]any{"status": FileStatusMerging}); err != nil {
			return err
		}
		info, err := t.st.CompleteMultipart(ctx, ref, req.Parts)
		if err != nil {
			return fmt.Errorf("filestore.CompleteMultipartUpload: complete: %w", err)
		}
		// Some drivers cannot report a size at completion.
		if info != nil && info.Size > 0 && b.Size > 0 && info.Size != b.Size {
			invalid = b
			if err := t.fileDAO.UpdateMap(ctx, req.ID, map[string]any{"blob_id": "", "multipart_upload_id": "", "status": FileStatusAborted}); err != nil {
				return err
			}
			return t.blobDAO.Delete(ctx, b.ID, "")
		}
		if err := t.fileDAO.UpdateMap(ctx, req.ID, map[string]any{"multipart_upload_id": "", "status": FileStatusCompleted}); err != nil {
			return err
		}
		file, err = t.Get(ctx, req.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if invalid != nil {
		_ = s.removeObject(ctx, invalid.StorageURI)
		return nil, ErrSizeMismatch
	}
	return file, nil
}

// ListParts 列出某个分片上传会话中已成功上传的分片，供客户端崩溃后续传。
// 受底层驱动的 Caps().ListParts 约束：不支持时返回 storage.ErrNotSupported。
func (s *Store) ListParts(ctx context.Context, id string, opts ...storage.ListPartsOption) (*storage.ListPartsOutput, error) {
	detail, err := s.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("filestore.ListParts: %w", err)
	}
	if detail.MultipartUploadID == "" {
		return nil, fmt.Errorf("%w: id=%s", ErrNotMultipartUpload, id)
	}
	if !s.st.Caps().ListParts {
		return nil, fmt.Errorf("filestore.ListParts: %w", storage.ErrNotSupported)
	}

	_, bucket, key, err := s.parseStorageURI(detail.StorageURI)
	if err != nil {
		return nil, fmt.Errorf("filestore.ListParts: %w", err)
	}

	out, err := s.st.ListParts(ctx, storage.MultipartRef{
		Bucket:   bucket,
		Key:      key,
		UploadID: detail.MultipartUploadID,
	}, opts...)
	if err != nil {
		return nil, fmt.Errorf("filestore.ListParts: %w", err)
	}
	if out == nil { // 驱动返回 (nil, nil) 时按空列表处理，避免上层解引用 panic
		out = &storage.ListPartsOutput{}
	}
	return out, nil
}

func (s *Store) AbortMultipartUpload(ctx context.Context, id string) error {
	return s.withSession(ctx, id, func(t *Store, b *blobEntity, ref storage.MultipartRef) error {
		if err := t.st.AbortMultipart(ctx, ref); err != nil {
			return fmt.Errorf("filestore.AbortMultipartUpload: abort: %w", err)
		}
		return t.fileDAO.UpdateMap(ctx, id, map[string]any{"status": FileStatusAborted, "multipart_upload_id": ""})
	})
}
