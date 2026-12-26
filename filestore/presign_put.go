package filestore

import (
	"context"
	"fmt"
	"time"

	"github.com/morehao/golib/storage"
)

// PresignPutUploadURL 为「服务端自行生成的 staging 对象 key」签发预签名 PUT URL。
//
// 与 UploadAndRecord 的分工：UploadAndRecord 由服务端亲自收字节；本方法只签发
// 一个指向调用方给定 key 的预签名 URL，客户端直传对象存储，字节不经过服务端。
// key 必须由调用方（即 ark-rag 这类业务方）按自己的暂存前缀生成，**不得由用户
// 文件名拼出**；本方法不校验 key 的命名空间，只透传签名。
//
// 语义与 PresignGetFileURL 一致：启用 WithAppScope 时 token 绑定 ctx 的 app
// （跨 app 转发被拒），缺 app fail-closed；ttl <= 0 时用协议默认值
// （storage.PresignTTLDefault）。返回的 PresignedRequest 含 Method/URL/Headers/
// ExpiresAt，调用方必须原样发送 Method + URL + Headers。
func (s *FileStore) PresignPutUploadURL(ctx context.Context, bucket, key string, ttl time.Duration) (*storage.PresignedRequest, error) {
	if key == "" {
		return nil, fmt.Errorf("%w: key is required", ErrInvalidArgument)
	}
	if bucket == "" {
		bucket = s.bucket
	}
	if _, err := s.requireApp(ctx); err != nil {
		return nil, fmt.Errorf("filestore.PresignPutUploadURL: %w", err)
	}
	expires, err := storage.ResolvePresignTTL(ttl)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignPutUploadURL: %w", err)
	}
	presigned, err := s.st.PresignPutObject(ctx, bucket, key, expires)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignPutUploadURL: presign: %w", err)
	}
	// token 绑 app：同 PresignGetFileURL / 分片 URL，防跨 app 转发越权写入。
	return s.applyPresignAppBound(ctx, presigned)
}

// RecordUploadedRequest 描述「对象已经落在 storage」的一次上传登记。
// 这是预签名直传之后的新登记形态：字节不再经过服务端，只需把已在 storage 的
// 对象（Bucket + Key）按 name/mime/sha/size 登记成一条 core_file_upload。
type RecordUploadedRequest struct {
	// Key 已在 storage 的对象 key（如 complete 校验通过后的 candidate key），
	// 落在 FileStore 构造时的 bucket 下。
	Key string
	// ContentHash 该对象内容的 SHA-256（调用方已校验）；同租户已有同 hash 的
	// core_file 时复用它（不改其 storage_uri），否则新建 core_file 指向该对象。
	ContentHash string
	// Size 对象字节数。
	Size int64
	// Name / MimeType / Scene 写进 core_file_upload 的展示与归类字段。
	Name     string
	MimeType string
	Scene    string
}

// RecordUploaded 用「已落在 storage 的对象 + name/mime/sha/size」登记一条
// core_file_upload（一次上传行为），并复用或创建对应的 core_file。
//
// 规则（与 UploadAndRecord 的落库语义一致，只是 bytes 已在 storage）：
//   - 同租户（app）已有同 content_hash 的 core_file：复用该行，**不改**其
//     storage_uri（内容寻址去重，同内容同对象）；本次传入的 Key 没有被引用。
//   - 没有：以 (Bucket, Key) 的 storage_uri 新建 core_file；
//   - 每次调用都新建一条 core_file_upload（哈希命中也新建），Status=completed。
//
// 失败回滚：新建 core_file 后写 upload 记录失败时，删除刚建的 core_file 行
// （它指向尚未被任何 upload 引用的对象）；复用已有 core_file 时不动它。
func (s *FileStore) RecordUploaded(ctx context.Context, req RecordUploadedRequest) (*FileDetail, error) {
	if req.ContentHash == "" || req.Key == "" {
		return nil, fmt.Errorf("%w: content_hash and key are required", ErrInvalidArgument)
	}
	if req.Size <= 0 {
		return nil, fmt.Errorf("%w: size must be positive", ErrInvalidArgument)
	}
	if _, err := s.requireApp(ctx); err != nil {
		return nil, fmt.Errorf("filestore.RecordUploaded: %w", err)
	}

	fh, err := s.fileDao.GetByCond(ctx, &fileCond{ContentHash: req.ContentHash})
	if err != nil {
		return nil, fmt.Errorf("filestore.RecordUploaded: get hash: %w", err)
	}
	created := false
	if fh == nil {
		fh = &FileEntity{
			ContentHash: req.ContentHash,
			Size:        req.Size,
			StorageURI:  s.buildStorageURI(req.Key),
		}
		if createErr := s.fileDao.Insert(ctx, fh); createErr != nil {
			// 插入竞态：并发登记同内容，回查命中即复用。
			found, lookupErr := s.fileDao.GetByCond(ctx, &fileCond{ContentHash: req.ContentHash})
			if lookupErr == nil && found != nil {
				fh = found
			} else {
				return nil, fmt.Errorf("filestore.RecordUploaded: create file hash: %w", createErr)
			}
		} else {
			created = true
		}
	}

	upload := &FileUploadEntity{
		FileID:   fh.ID,
		Name:     req.Name,
		MimeType: req.MimeType,
		Scene:    req.Scene,
		Status:   FileStatusCompleted,
	}
	if err := s.uploadDao.Insert(ctx, upload); err != nil {
		if created {
			_ = s.fileDao.Delete(ctx, fh.ID, "")
		}
		return nil, fmt.Errorf("filestore.RecordUploaded: create record: %w", err)
	}
	return s.fillFileDetail(ctx, upload)
}
