package filestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/morehao/golib/storage"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// defaultUploadExpiry 上传任务默认有效期（接受上传请求的截止时间）。
const defaultUploadExpiry = defaultPresignExpiry

// GetUpload 读取当前应用的上传任务。
func (s *Store) GetUpload(ctx context.Context, id string) (*UploadTask, error) {
	u, err := s.uploadDAO.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("filestore.GetUpload: %w", err)
	}
	if u == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrUploadNotFound, id)
	}
	return uploadFromEntity(u), nil
}

// CreateUpload 创建上传任务（分片上传或预签名直传）。
//
// 服务端分配 Upload.ID 与候选 Key；候选 Key 全局唯一（服务端生成）。
func (s *Store) CreateUpload(ctx context.Context, req CreateUploadRequest) (*UploadTask, error) {
	if req.Mode != UploadModeMultipart && req.Mode != UploadModePresigned {
		return nil, fmt.Errorf("%w: mode must be %q or %q", ErrInvalidArgument, UploadModeMultipart, UploadModePresigned)
	}
	if req.ExpectedHash != "" && (len(req.ExpectedHash) != 64 || !isHex(req.ExpectedHash)) {
		return nil, fmt.Errorf("%w: expected_hash must be a 64-char hex SHA-256", ErrInvalidArgument)
	}
	if req.ExpectedSize != nil && *req.ExpectedSize < 0 {
		return nil, fmt.Errorf("%w: expected_size must not be negative", ErrInvalidArgument)
	}
	if _, err := s.requireApp(ctx); err != nil {
		return nil, fmt.Errorf("filestore.CreateUpload: %w", err)
	}
	key, err := s.newObjectKey()
	if err != nil {
		return nil, fmt.Errorf("filestore.CreateUpload: %w", err)
	}
	u := &uploadEntity{
		Mode:       req.Mode,
		Status:     UploadStatusUploading,
		Name:       req.Name,
		Scene:      req.Scene,
		StorageURI: s.buildStorageURI(key),
		ExpiresAt:  time.Now().Add(defaultUploadExpiry),
	}
	if req.ExpectedHash != "" {
		h := strings.ToLower(req.ExpectedHash)
		u.ExpectedHash = &h
	}
	if req.ExpectedSize != nil {
		v := *req.ExpectedSize
		u.ExpectedSize = &v
	}

	if req.Mode == UploadModeMultipart {
		if !s.st.Caps().Multipart {
			return nil, fmt.Errorf("filestore.CreateUpload: %w", storage.ErrNotSupported)
		}
		var size int64
		if req.ExpectedSize != nil {
			size = *req.ExpectedSize
		}
		session, err := s.st.CreateMultipart(ctx, s.bucket, key, storage.CreateMultipartInput{Size: size})
		if err != nil {
			return nil, fmt.Errorf("filestore.CreateUpload: create multipart upload: %w", err)
		}
		u.MultipartUploadID = session
	}
	if err := s.uploadDAO.Insert(ctx, u); err != nil {
		if u.MultipartUploadID != "" {
			_ = s.st.AbortMultipart(ctx, storage.MultipartRef{Bucket: s.bucket, Key: key, UploadID: u.MultipartUploadID})
		}
		return nil, fmt.Errorf("filestore.CreateUpload: %w", err)
	}
	return uploadFromEntity(u), nil
}

// ensureUploadAccepting 校验任务仍处于可接受上传请求的状态，过期则把任务置为 expired。
func (s *Store) ensureUploadAccepting(ctx context.Context, u *uploadEntity) error {
	if u.Status != UploadStatusUploading {
		return fmt.Errorf("%w: status=%s", ErrUploadNotActive, u.Status)
	}
	if !u.ExpiresAt.IsZero() && time.Now().After(u.ExpiresAt) {
		_ = s.markUploadStatus(ctx, u.ID, UploadStatusUploading, UploadStatusExpired)
		return fmt.Errorf("%w: id=%s", ErrUploadExpired, u.ID)
	}
	return nil
}

// markUploadStatus 条件更新状态（仅当当前状态为 from 时生效）。
func (s *Store) markUploadStatus(ctx context.Context, id string, from, to UploadStatus) error {
	return s.uploadDAO.DB(ctx).Model(&uploadEntity{}).
		Where("id = ? AND status = ?", id, from).
		Update("status", to).Error
}

// PresignUploadPart 为分片上传任务的某个分片签发预签名 URL。
func (s *Store) PresignUploadPart(ctx context.Context, uploadID string, partNum int32, opts ...PresignOption) (*storage.PresignedRequest, error) {
	u, err := s.uploadDAO.GetByID(ctx, uploadID)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignUploadPart: %w", err)
	}
	if u == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrUploadNotFound, uploadID)
	}
	if u.Mode != UploadModeMultipart {
		return nil, fmt.Errorf("%w: mode=%s", ErrUploadModeMismatch, u.Mode)
	}
	if err := s.ensureUploadAccepting(ctx, u); err != nil {
		return nil, fmt.Errorf("filestore.PresignUploadPart: %w", err)
	}
	if u.MultipartUploadID == "" {
		return nil, fmt.Errorf("%w: id=%s", ErrNotMultipartUpload, uploadID)
	}
	if partNum <= 0 {
		return nil, fmt.Errorf("%w: part_number must be positive", ErrInvalidArgument)
	}

	_, bucket, key, err := s.parseStorageURI(u.StorageURI)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignUploadPart: %w", err)
	}

	expires := applyPresignOptions(opts...)
	presigned, err := s.st.PresignUploadPartObject(ctx, storage.MultipartRef{
		Bucket:   bucket,
		Key:      key,
		UploadID: u.MultipartUploadID,
	}, partNum, expires)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignUploadPart: presign: %w", err)
	}
	return s.applyPresignAppBound(ctx, presigned)
}

// ListParts 列出分片上传任务已成功上传的分片。
func (s *Store) ListParts(ctx context.Context, uploadID string, opts ...storage.ListPartsOption) (*storage.ListPartsOutput, error) {
	u, err := s.uploadDAO.GetByID(ctx, uploadID)
	if err != nil {
		return nil, fmt.Errorf("filestore.ListParts: %w", err)
	}
	if u == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrUploadNotFound, uploadID)
	}
	if u.Mode != UploadModeMultipart {
		return nil, fmt.Errorf("%w: mode=%s", ErrUploadModeMismatch, u.Mode)
	}
	if u.MultipartUploadID == "" {
		return nil, fmt.Errorf("%w: id=%s", ErrNotMultipartUpload, uploadID)
	}
	if !s.st.Caps().ListParts {
		return nil, fmt.Errorf("filestore.ListParts: %w", storage.ErrNotSupported)
	}

	_, bucket, key, err := s.parseStorageURI(u.StorageURI)
	if err != nil {
		return nil, fmt.Errorf("filestore.ListParts: %w", err)
	}

	out, err := s.st.ListParts(ctx, storage.MultipartRef{
		Bucket:   bucket,
		Key:      key,
		UploadID: u.MultipartUploadID,
	}, opts...)
	if err != nil {
		return nil, fmt.Errorf("filestore.ListParts: %w", err)
	}
	if out == nil {
		out = &storage.ListPartsOutput{}
	}
	return out, nil
}

// AbortUpload 主动取消上传任务：终止未完成分片会话并置任务为 aborted。
// 与"删除已落盘对象"分开处理：这里不删除任何已写入的对象。
func (s *Store) AbortUpload(ctx context.Context, uploadID string) error {
	u, err := s.uploadDAO.GetByID(ctx, uploadID)
	if err != nil {
		return fmt.Errorf("filestore.AbortUpload: %w", err)
	}
	if u == nil {
		return fmt.Errorf("%w: id=%s", ErrUploadNotFound, uploadID)
	}
	if u.Status == UploadStatusAborted {
		return nil
	}
	if u.Status != UploadStatusUploading {
		return fmt.Errorf("%w: status=%s", ErrUploadNotActive, u.Status)
	}
	// 条件更新，只有抢到 uploading -> aborted 的请求才去终止分片会话。
	res := s.uploadDAO.DB(ctx).Model(&uploadEntity{}).
		Where("id = ? AND status = ?", uploadID, UploadStatusUploading).
		Update("status", UploadStatusAborted)
	if res.Error != nil {
		return fmt.Errorf("filestore.AbortUpload: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: id=%s", ErrUploadNotActive, uploadID)
	}
	if u.Mode == UploadModeMultipart && u.MultipartUploadID != "" {
		if _, bucket, key, perr := s.parseStorageURI(u.StorageURI); perr == nil {
			if aerr := s.st.AbortMultipart(ctx, storage.MultipartRef{
				Bucket: bucket, Key: key, UploadID: u.MultipartUploadID,
			}); aerr != nil {
				return fmt.Errorf("filestore.AbortUpload: abort multipart: %w", aerr)
			}
		}
	}
	return nil
}

// claimCompleting 条件更新 uploading -> completing；只有抢到执行权的请求返回 true。
func (s *Store) claimCompleting(ctx context.Context, id string) (bool, error) {
	res := s.uploadDAO.DB(ctx).Model(&uploadEntity{}).
		Where("id = ? AND status = ?", id, UploadStatusUploading).
		Update("status", UploadStatusCompleting)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// CompleteUpload 完成上传任务并返回结果 File。
//
// 状态流转：uploading -> completing（条件更新认领）-> completed。
// 已完成的任务返回原 FileID，不重复建档，也不恢复已删除文件。
// 并发请求只有一个执行者，其他请求返回 ErrUploadInProgress。
func (s *Store) CompleteUpload(ctx context.Context, req CompleteUploadRequest) (*File, error) {
	if req.ID == "" {
		return nil, fmt.Errorf("%w: upload id is required", ErrInvalidArgument)
	}
	u, err := s.uploadDAO.GetByID(ctx, req.ID)
	if err != nil {
		return nil, fmt.Errorf("filestore.CompleteUpload: %w", err)
	}
	if u == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrUploadNotFound, req.ID)
	}

	switch u.Status {
	case UploadStatusCompleted:
		return s.completedFile(ctx, u)
	case UploadStatusCompleting:
		return s.resumeCompleting(ctx, u)
	case UploadStatusUploading:
		// continue below
	default:
		return nil, fmt.Errorf("%w: status=%s", ErrUploadNotActive, u.Status)
	}
	if err := s.ensureUploadAccepting(ctx, u); err != nil {
		return nil, fmt.Errorf("filestore.CompleteUpload: %w", err)
	}

	claimed, err := s.claimCompleting(ctx, req.ID)
	if err != nil {
		return nil, fmt.Errorf("filestore.CompleteUpload: %w", err)
	}
	if !claimed {
		fresh, rerr := s.uploadDAO.GetByID(ctx, req.ID)
		if rerr != nil {
			return nil, rerr
		}
		if fresh != nil && fresh.Status == UploadStatusCompleted {
			return s.completedFile(ctx, fresh)
		}
		if fresh != nil && fresh.Status == UploadStatusCompleting {
			return s.resumeCompleting(ctx, fresh)
		}
		return nil, fmt.Errorf("%w: id=%s", ErrUploadInProgress, req.ID)
	}
	return s.finishUpload(ctx, u, req.Parts)
}

// completedFile 取已完成任务的原结果 File；File 已删除时返回 ErrFileNotFound（不重建）。
func (s *Store) completedFile(ctx context.Context, u *uploadEntity) (*File, error) {
	if u.FileID == nil || *u.FileID == "" {
		return nil, fmt.Errorf("%w: upload %s has no result file", ErrUploadNotFound, u.ID)
	}
	rec, err := s.fileDAO.GetByID(ctx, *u.FileID)
	if err != nil {
		return nil, fmt.Errorf("filestore.CompleteUpload: %w", err)
	}
	if rec == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrFileNotFound, *u.FileID)
	}
	return s.fillFile(ctx, rec)
}

// finishUpload 在已认领 completing 之后：事务外合并/回读校验，再在短事务内登记 Blob 与 File。
func (s *Store) finishUpload(ctx context.Context, u *uploadEntity, parts []storage.PartInfo) (*File, error) {
	spec, err := s.mergeAndVerify(ctx, u, parts)
	if err != nil {
		_ = s.markUploadStatus(ctx, u.ID, UploadStatusCompleting, UploadStatusFailed)
		return nil, err
	}
	return s.registerCompletedUpload(ctx, u.ID, spec)
}

// resumeCompleting 恢复停留在 completing 的任务：先按任务地址核验最终对象是否已落盘，
// 已落盘则继续登记；未落盘（可能仍在合并中）返回 ErrUploadInProgress。
func (s *Store) resumeCompleting(ctx context.Context, u *uploadEntity) (*File, error) {
	_, bucket, key, err := s.parseStorageURI(u.StorageURI)
	if err != nil {
		return nil, fmt.Errorf("filestore.CompleteUpload: %w", err)
	}
	if _, herr := s.st.HeadObject(ctx, bucket, key); herr != nil {
		return nil, fmt.Errorf("%w: id=%s", ErrUploadInProgress, u.ID)
	}
	spec, err := s.digestUploadedObject(ctx, u)
	if err != nil {
		_ = s.markUploadStatus(ctx, u.ID, UploadStatusCompleting, UploadStatusFailed)
		return nil, err
	}
	return s.registerCompletedUpload(ctx, u.ID, spec)
}

// mergeAndVerify 事务外完成存储端合并并回读计算完整 SHA-256 / 大小 / MIME。
func (s *Store) mergeAndVerify(ctx context.Context, u *uploadEntity, parts []storage.PartInfo) (blobSpec, error) {
	_, bucket, key, err := s.parseStorageURI(u.StorageURI)
	if err != nil {
		return blobSpec{}, fmt.Errorf("filestore.CompleteUpload: %w", err)
	}
	if u.Mode == UploadModeMultipart {
		// 恢复场景：之前可能已合并成功（对象已落盘），此时不再重复合并。
		if _, herr := s.st.HeadObject(ctx, bucket, key); herr != nil {
			if u.MultipartUploadID == "" {
				return blobSpec{}, fmt.Errorf("%w: id=%s", ErrNotMultipartUpload, u.ID)
			}
			if _, err := s.st.CompleteMultipart(ctx, storage.MultipartRef{
				Bucket: bucket, Key: key, UploadID: u.MultipartUploadID,
			}, parts); err != nil {
				// 合并结果未知：若对象已落盘则继续校验登记，否则按失败处理。
				if _, herr2 := s.st.HeadObject(ctx, bucket, key); herr2 != nil {
					return blobSpec{}, fmt.Errorf("filestore.CompleteUpload: complete multipart: %w", err)
				}
			}
		}
	}

	// 预签名直传完成后，候选 Key 仍可能被仍有效的上传凭证覆盖（预签名 PUT 无法保证不可覆盖）。
	// 把候选对象复制到服务端独占新 Key，再对最终对象校验。
	finalURI := u.StorageURI
	if u.Mode == UploadModePresigned {
		promoted, perr := s.promoteCandidate(ctx, u.StorageURI)
		if perr != nil {
			return blobSpec{}, fmt.Errorf("filestore.CompleteUpload: promote candidate: %w", perr)
		}
		finalURI = promoted
	}

	spec, err := s.digestObject(ctx, finalURI)
	if err != nil {
		return blobSpec{}, err
	}
	if u.ExpectedHash != nil && *u.ExpectedHash != "" && !strings.EqualFold(*u.ExpectedHash, spec.ContentHash) {
		return blobSpec{}, fmt.Errorf("%w: expected_hash does not match uploaded content", ErrHashMismatch)
	}
	if u.ExpectedSize != nil && *u.ExpectedSize != spec.Size {
		return blobSpec{}, fmt.Errorf("%w: expected size %d, got %d", ErrSizeMismatch, *u.ExpectedSize, spec.Size)
	}
	return spec, nil
}

// digestUploadedObject 按任务当前 storage_uri 回读计算内容摘要。
func (s *Store) digestUploadedObject(ctx context.Context, u *uploadEntity) (blobSpec, error) {
	spec, err := s.digestObject(ctx, u.StorageURI)
	if err != nil {
		return blobSpec{}, err
	}
	if u.ExpectedHash != nil && *u.ExpectedHash != "" && !strings.EqualFold(*u.ExpectedHash, spec.ContentHash) {
		return blobSpec{}, fmt.Errorf("%w: expected_hash does not match uploaded content", ErrHashMismatch)
	}
	if u.ExpectedSize != nil && *u.ExpectedSize != spec.Size {
		return blobSpec{}, fmt.Errorf("%w: expected size %d, got %d", ErrSizeMismatch, *u.ExpectedSize, spec.Size)
	}
	return spec, nil
}

// digestObject 回读对象并计算完整 SHA-256、实际大小和内容类型。
func (s *Store) digestObject(ctx context.Context, uri string) (blobSpec, error) {
	_, bucket, key, err := s.parseStorageURI(uri)
	if err != nil {
		return blobSpec{}, err
	}
	result, err := s.st.GetObject(ctx, bucket, key)
	if err != nil {
		return blobSpec{}, fmt.Errorf("filestore: read object: %w", err)
	}
	defer result.Body.Close()
	hs := &hashSniffReader{r: result.Body, hash: sha256.New(), maxLen: 512}
	if _, err := io.Copy(io.Discard, hs); err != nil {
		return blobSpec{}, fmt.Errorf("filestore: read object: %w", err)
	}
	size := hs.n
	return blobSpec{
		ContentHash: hex.EncodeToString(hs.hash.Sum(nil)),
		Size:        size,
		MimeType:    detectMimeType(hs.sniff, size),
		StorageURI:  uri,
	}, nil
}

// promoteCandidate 把候选对象复制到服务端独占的新 Key，返回新 URI（原对象不删除）。
func (s *Store) promoteCandidate(ctx context.Context, candidateURI string) (string, error) {
	_, bucket, srcKey, err := s.parseStorageURI(candidateURI)
	if err != nil {
		return "", err
	}
	newKey, err := s.newObjectKey()
	if err != nil {
		return "", err
	}
	if s.st.Caps().ServerSideCopy {
		if err := s.st.CopyObject(ctx, bucket, srcKey, bucket, newKey); err != nil {
			return "", err
		}
		return s.buildStorageURI(newKey), nil
	}
	// 无服务端复制能力：回读再写。
	result, err := s.st.GetObject(ctx, bucket, srcKey)
	if err != nil {
		return "", err
	}
	defer result.Body.Close()
	if _, err := s.st.PutObject(ctx, bucket, newKey, result.Body); err != nil {
		return "", err
	}
	return s.buildStorageURI(newKey), nil
}

// registerCompletedUpload 在短事务内锁定任务、复核状态、登记 Blob、创建 File 并写回结果。
// 若 content_hash 唯一键被并发写入抢先，按获胜记录重试（读取后复用）。
func (s *Store) registerCompletedUpload(ctx context.Context, uploadID string, spec blobSpec) (*File, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		f, terminal, err := s.registerCompletedUploadTx(ctx, uploadID, spec)
		if err == nil {
			return f, nil
		}
		if terminal {
			return nil, err
		}
		lastErr = err
		if !s.contentHashExists(ctx, spec.ContentHash) {
			break
		}
	}
	return nil, lastErr
}

// registerCompletedUploadTx 单个事务内：锁任务 -> 复核 completing -> 登记 Blob -> 建 File -> 写回结果。
// terminal=true 表示无需再重试（如任务状态已变）。
func (s *Store) registerCompletedUploadTx(ctx context.Context, uploadID string, spec blobSpec) (*File, bool, error) {
	var result *File
	err := s.blobDAO.DB(ctx).Transaction(func(tx *gorm.DB) error {
		scoped := s.withTx(tx)
		var row uploadEntity
		if err := tx.Model(&uploadEntity{}).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", uploadID).Take(&row).Error; err != nil {
			return err
		}
		if row.Status == UploadStatusCompleted && row.FileID != nil {
			// 已被其他请求完成：返回原结果，不重复建档。
			result = &File{ID: *row.FileID}
			return nil
		}
		if row.Status != UploadStatusCompleting {
			return fmt.Errorf("%w: status=%s", ErrUploadNotActive, row.Status)
		}
		blob, err := scoped.registerBlobInTx(ctx, spec)
		if err != nil {
			return err
		}
		rec := &fileEntity{BlobID: blob.ID, Name: row.Name, Scene: row.Scene}
		if err := scoped.fileDAO.Insert(ctx, rec); err != nil {
			return err
		}
		now := time.Now()
		if err := scoped.uploadDAO.UpdateMap(ctx, uploadID, map[string]any{
			"file_id":      rec.ID,
			"completed_at": now,
			"status":       UploadStatusCompleted,
		}); err != nil {
			return err
		}
		result = fileFromBlob(rec, blob)
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if result != nil && result.BlobID == "" {
		// 走到"已完成"的早退分支：补全内容元数据。
		filled, ferr := s.Get(ctx, result.ID)
		if ferr != nil {
			return nil, true, ferr
		}
		return filled, true, nil
	}
	return result, true, nil
}
