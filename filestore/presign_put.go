package filestore

import (
	"context"
	"fmt"

	"github.com/morehao/golib/storage"
)

// PresignPut 为「预签名直传任务」的候选 Key 签发预签名 PUT URL。
//
// 签名只允许写入该任务绑定的候选目标（token 绑定 bucket/key/op/有效期）；
// 调用方按 Upload.ID 定位任务，不再接受任意自定义 Key。
// 语义与 PresignGet 一致：启用 WithAppScope 时 token 绑定 ctx 的 app；
// 不指定有效期时使用默认值。
func (s *Store) PresignPut(ctx context.Context, uploadID string, opts ...PresignOption) (*storage.PresignedRequest, error) {
	u, err := s.uploadDAO.GetByID(ctx, uploadID)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignPut: %w", err)
	}
	if u == nil {
		return nil, fmt.Errorf("%w: id=%s", ErrUploadNotFound, uploadID)
	}
	if u.Mode != UploadModePresigned {
		return nil, fmt.Errorf("%w: mode=%s", ErrUploadModeMismatch, u.Mode)
	}
	if err := s.ensureUploadAccepting(ctx, u); err != nil {
		return nil, fmt.Errorf("filestore.PresignPut: %w", err)
	}
	_, bucket, key, err := s.parseStorageURI(u.StorageURI)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignPut: %w", err)
	}
	expires := applyPresignOptions(opts...)
	presigned, err := s.st.PresignPutObject(ctx, bucket, key, expires)
	if err != nil {
		return nil, fmt.Errorf("filestore.PresignPut: presign: %w", err)
	}
	return s.applyPresignAppBound(ctx, presigned)
}
