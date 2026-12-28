package filestore

import (
	"context"
	"fmt"

	"gorm.io/gorm"
)

// blobSpec 已校验通过的待登记内容。ContentHash 为小写十六进制 SHA-256，StorageURI 为规范化地址。
type blobSpec struct {
	ContentHash string
	Size        int64
	MimeType    string
	StorageURI  string
}

// withTx 返回绑定事务的 Store 副本（三个 DAO 一起切换）。
func (s *Store) withTx(tx *gorm.DB) *Store {
	scoped := *s
	scoped.blobDAO = s.blobDAO.WithTx(tx)
	scoped.fileDAO = s.fileDAO.WithTx(tx)
	scoped.uploadDAO = s.uploadDAO.WithTx(tx)
	return &scoped
}

// registerBlobAndFile 统一登记事务：登记全局 Blob（按 content_hash 去重）并创建当前应用的 File。
//
// 语义：
//   - 按 content_hash 插入 Blob；命中已有 Blob 时沿用原 URI（不覆盖已有 MIME）。
//   - 唯一键竞争时读取获胜记录并核对大小；只处理哈希冲突，其他错误原样返回。
//   - 若驱动使事务失效，回滚后在新事务中重试（重试时先按 content_hash 读到获胜记录）。
//   - 校验同哈希大小一致（不一致返回 ErrSizeMismatch）。
func (s *Store) registerBlobAndFile(ctx context.Context, spec blobSpec, name, scene string) (*File, error) {
	if spec.ContentHash == "" || spec.StorageURI == "" {
		return nil, fmt.Errorf("%w: content_hash and storage_uri are required", ErrInvalidArgument)
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		f, err := s.registerBlobAndFileTx(ctx, spec, name, scene)
		if err == nil {
			return f, nil
		}
		lastErr = err
		// A concurrent writer can win the content_hash unique key. The winning
		// record is now visible; retry in a fresh transaction where the lookup
		// path will pick it up. Any other error is returned as-is.
		if !s.contentHashExists(ctx, spec.ContentHash) {
			break
		}
	}
	return nil, lastErr
}

// contentHashExists 读取全局 Blob by content_hash，用于判断失败是否源于哈希唯一键竞争。
func (s *Store) contentHashExists(ctx context.Context, contentHash string) bool {
	b, err := s.blobDAO.GetByCond(ctx, &blobCond{ContentHash: contentHash})
	return err == nil && b != nil
}

// registerBlobAndFileTx 单个事务内的登记：先按 content_hash 查，命中则校验大小后复用；
// 未命中则插入 Blob 再建 File。
func (s *Store) registerBlobAndFileTx(ctx context.Context, spec blobSpec, name, scene string) (*File, error) {
	var result *File
	err := s.blobDAO.DB(ctx).Transaction(func(tx *gorm.DB) error {
		scoped := s.withTx(tx)
		blob, err := scoped.registerBlobInTx(ctx, spec)
		if err != nil {
			return err
		}
		rec := &fileEntity{BlobID: blob.ID, Name: name, Scene: scene}
		if err := scoped.fileDAO.Insert(ctx, rec); err != nil {
			return err
		}
		result = fileFromBlob(rec, blob)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// registerBlobInTx 在给定事务 Store 内登记 Blob 并返回最终 Blob 记录。
// 已存在同 content_hash 的记录时校验大小一致并复用（不覆盖已有 MIME/URI）。
func (s *Store) registerBlobInTx(ctx context.Context, spec blobSpec) (*blobEntity, error) {
	blob, err := s.blobDAO.GetByCond(ctx, &blobCond{ContentHash: spec.ContentHash})
	if err != nil {
		return nil, err
	}
	if blob != nil {
		if blob.Size != spec.Size {
			return nil, fmt.Errorf("%w: content_hash=%s existing_size=%d new_size=%d", ErrSizeMismatch, spec.ContentHash, blob.Size, spec.Size)
		}
		return blob, nil
	}
	blob = &blobEntity{
		ContentHash: spec.ContentHash,
		Size:        spec.Size,
		MimeType:    spec.MimeType,
		StorageURI:  spec.StorageURI,
	}
	if err := s.blobDAO.Insert(ctx, blob); err != nil {
		return nil, err
	}
	return blob, nil
}
