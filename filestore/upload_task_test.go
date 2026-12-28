package filestore

import (
	"context"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/morehao/golib/storage"
	"github.com/stretchr/testify/require"
)

func newLocalSignedStoreWithStorage(t *testing.T) (*Store, storage.Storage) {
	t.Helper()
	st, err := storage.New(storage.DriverLocal, storage.Config{
		BaseDir:    t.TempDir(),
		BaseURL:    "http://files.local",
		SignSecret: tokenTestSecret,
	})
	require.NoError(t, err)
	fs, err := New(newTestDB(t), st, localTestBucket, WithAppScope(), WithSignSecret(tokenTestSecret))
	require.NoError(t, err)
	return fs, st
}

func TestCreateUpload_Validation(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	_, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: "bogus"})
	require.ErrorIs(t, err, ErrInvalidArgument)
	_, err = fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModeMultipart, ExpectedHash: "not-hex"})
	require.ErrorIs(t, err, ErrInvalidArgument)
	neg := int64(-1)
	_, err = fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, ExpectedSize: &neg})
	require.ErrorIs(t, err, ErrInvalidArgument)
	_, err = fs.CreateUpload(context.Background(), CreateUploadRequest{Mode: UploadModePresigned})
	require.Error(t, err, "appScope 开启时缺 app 必须 fail-closed")
}

func TestGetUpload_NotFound(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	_, err := fs.GetUpload(testCtxForApp("app-a"), "nope")
	require.ErrorIs(t, err, ErrUploadNotFound)
}

// TestMultipartLifecycle 创建分片任务 -> 分片预签名 -> 上传分片 -> 完成 -> File。
func TestMultipartLifecycle(t *testing.T) {
	fs, st := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModeMultipart, Name: "big.bin", Scene: "s"})
	require.NoError(t, err)
	require.Equal(t, UploadStatusUploading, up.Status)
	require.NotEmpty(t, up.MultipartUploadID)
	require.Equal(t, up.MultipartUploadID, up.MultipartUploadID)

	// 分片预签名 URL 绑定该会话 / 分片号。
	presigned, err := fs.PresignUploadPart(ctx, up.ID, 1, WithExpires(time.Hour))
	require.NoError(t, err)
	u, err := url.Parse(presigned.URL)
	require.NoError(t, err)
	q := u.Query()
	_, bucket, key, err := fs.parseStorageURI(up.StorageURI)
	require.NoError(t, err)
	payload, err := VerifyPresignedTokenForContext(ctx, tokenTestSecret, bucket, key, storage.PresignOpPutPart, q.Get("token"), q.Get("expires"))
	require.NoError(t, err)
	require.Equal(t, up.MultipartUploadID, payload.UploadID)
	require.Equal(t, 1, payload.PartNumber)

	// 直接用 driver 上传两个分片。
	p1, err := st.UploadPart(ctx, storage.MultipartRef{Bucket: bucket, Key: key, UploadID: up.MultipartUploadID}, 1, strings.NewReader("part-one-"))
	require.NoError(t, err)
	p2, err := st.UploadPart(ctx, storage.MultipartRef{Bucket: bucket, Key: key, UploadID: up.MultipartUploadID}, 2, strings.NewReader("part-two"))
	require.NoError(t, err)

	// ListParts 列出已上传分片。
	out, err := fs.ListParts(ctx, up.ID)
	require.NoError(t, err)
	require.Len(t, out.Parts, 2)

	f, err := fs.CompleteUpload(ctx, CompleteUploadRequest{
		ID:    up.ID,
		Parts: []storage.PartInfo{{PartNumber: 1, ETag: p1.ETag}, {PartNumber: 2, ETag: p2.ETag}},
	})
	require.NoError(t, err)
	require.Equal(t, "big.bin", f.Name)
	require.Equal(t, "s", f.Scene)
	require.Equal(t, sha256Of("part-one-part-two"), f.ContentHash)
	require.Equal(t, int64(len("part-one-part-two")), f.Size)

	got, err := fs.GetUpload(ctx, up.ID)
	require.NoError(t, err)
	require.Equal(t, UploadStatusCompleted, got.Status)
	require.Equal(t, f.ID, got.FileID)
	require.NotNil(t, got.CompletedAt)
}

// TestMultipartComplete_Idempotent 重复完成返回原 File，不重复建档。
func TestMultipartComplete_Idempotent(t *testing.T) {
	fs, st := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModeMultipart, Name: "big.bin"})
	require.NoError(t, err)
	_, bucket, key, _ := fs.parseStorageURI(up.StorageURI)
	p, err := st.UploadPart(ctx, storage.MultipartRef{Bucket: bucket, Key: key, UploadID: up.MultipartUploadID}, 1, strings.NewReader("data"))
	require.NoError(t, err)

	f1, err := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID, Parts: []storage.PartInfo{{PartNumber: 1, ETag: p.ETag}}})
	require.NoError(t, err)
	f2, err := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID, Parts: []storage.PartInfo{{PartNumber: 1, ETag: p.ETag}}})
	require.NoError(t, err)
	require.Equal(t, f1.ID, f2.ID)

	files, err := fs.fileDAO.GetListByCond(ctx, &fileCond{})
	require.NoError(t, err)
	require.Len(t, files, 1, "同一任务最多生成一个 File")
}

// TestPresignedLifecycle 预签名直传：sign -> client PUT -> complete -> File。
func TestPresignedLifecycle(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	content := "presigned-content"
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.txt"})
	require.NoError(t, err)

	presigned, err := fs.PresignPut(ctx, up.ID, WithExpires(time.Hour))
	require.NoError(t, err)
	require.NotEmpty(t, presigned.URL)
	_, bucket, key, err := fs.parseStorageURI(up.StorageURI)
	require.NoError(t, err)

	_, err = fs.HandlePresignedPut(ctx, bucket, key, strings.NewReader(content), "")
	require.NoError(t, err)

	f, err := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.NoError(t, err)
	require.Equal(t, sha256Of(content), f.ContentHash)
	require.Equal(t, int64(len(content)), f.Size)
}

// TestPresignedOldCredentialCannotRewrite 使用旧直传签名重写候选对象，已登记内容保持不变。
func TestPresignedOldCredentialCannotRewrite(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	content := "original-content"
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.txt"})
	require.NoError(t, err)
	_, bucket, key, err := fs.parseStorageURI(up.StorageURI)
	require.NoError(t, err)
	_, err = fs.HandlePresignedPut(ctx, bucket, key, strings.NewReader(content), "")
	require.NoError(t, err)
	f, err := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.NoError(t, err)

	// 旧直传凭证仍可重写候选 key（候选地址存储端仍可用）。
	_, err = fs.HandlePresignedPut(ctx, bucket, key, strings.NewReader("attacker-content"), "")
	require.NoError(t, err)

	// 已登记内容不变（指向独立的新 key）。
	rc, detail, err := fs.Open(ctx, f.ID)
	require.NoError(t, err)
	body, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	require.Equal(t, content, string(body))
	require.Equal(t, sha256Of(content), detail.ContentHash)
	require.NotEqual(t, up.StorageURI, detail.StorageURI, "预签名直传的最终对象应与候选地址不同")
}

// TestCompleteUpload_ExpectedHashMismatch 预期哈希不符 -> ErrHashMismatch 且不建 File。
func TestCompleteUpload_ExpectedHashMismatch(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{
		Mode: UploadModePresigned, Name: "p.txt", ExpectedHash: sha256Of("expected"),
	})
	require.NoError(t, err)
	_, bucket, key, _ := fs.parseStorageURI(up.StorageURI)
	_, err = fs.HandlePresignedPut(ctx, bucket, key, strings.NewReader("actual"), "")
	require.NoError(t, err)

	_, err = fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.ErrorIs(t, err, ErrHashMismatch)

	files, err := fs.fileDAO.GetListByCond(ctx, &fileCond{})
	require.NoError(t, err)
	require.Empty(t, files)
	got, err := fs.GetUpload(ctx, up.ID)
	require.NoError(t, err)
	require.Equal(t, UploadStatusFailed, got.Status)
}

// TestCompleteUpload_Expired 过期任务完成被拒并置 expired。
func TestCompleteUpload_Expired(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.txt"})
	require.NoError(t, err)
	require.NoError(t, fs.uploadDAO.UpdateMap(ctx, up.ID, map[string]any{"expires_at": time.Now().Add(-time.Minute)}))
	_, err = fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.ErrorIs(t, err, ErrUploadExpired)
	got, err := fs.GetUpload(ctx, up.ID)
	require.NoError(t, err)
	require.Equal(t, UploadStatusExpired, got.Status)
}

// TestAbortUpload 取消任务：uploading -> aborted，之后不可完成。
func TestAbortUpload(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.txt"})
	require.NoError(t, err)
	require.NoError(t, fs.AbortUpload(ctx, up.ID))
	got, err := fs.GetUpload(ctx, up.ID)
	require.NoError(t, err)
	require.Equal(t, UploadStatusAborted, got.Status)
	require.NoError(t, fs.AbortUpload(ctx, up.ID), "重复取消幂等")
	_, err = fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.ErrorIs(t, err, ErrUploadNotActive)
}

// TestCompleteUpload_WhileCompleting 任务处于 completing（仍未落盘）时其他请求返回处理中。
func TestCompleteUpload_WhileCompleting(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.txt"})
	require.NoError(t, err)
	require.NoError(t, fs.uploadDAO.UpdateMap(ctx, up.ID, map[string]any{"status": UploadStatusCompleting}))
	_, err = fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.ErrorIs(t, err, ErrUploadInProgress)
}

// TestCompleteUpload_ResumeAfterMerge 合并已落盘但状态停在 completing 时，可继续登记。
func TestCompleteUpload_ResumeAfterMerge(t *testing.T) {
	fs, st := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModeMultipart, Name: "big.bin"})
	require.NoError(t, err)
	_, bucket, key, _ := fs.parseStorageURI(up.StorageURI)
	p, err := st.UploadPart(ctx, storage.MultipartRef{Bucket: bucket, Key: key, UploadID: up.MultipartUploadID}, 1, strings.NewReader("data"))
	require.NoError(t, err)
	// 事务外合并成功，但状态停在 completing（模拟合并后 DB 提交失败）。
	_, err = st.CompleteMultipart(ctx, storage.MultipartRef{Bucket: bucket, Key: key, UploadID: up.MultipartUploadID}, []storage.PartInfo{{PartNumber: 1, ETag: p.ETag}})
	require.NoError(t, err)
	require.NoError(t, fs.uploadDAO.UpdateMap(ctx, up.ID, map[string]any{"status": UploadStatusCompleting}))

	f, err := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.NoError(t, err)
	require.Equal(t, sha256Of("data"), f.ContentHash)
	got, err := fs.GetUpload(ctx, up.ID)
	require.NoError(t, err)
	require.Equal(t, UploadStatusCompleted, got.Status)
}

// TestCompleteUpload_AfterResultFileDeleted 结果 File 已删除后重复完成 -> ErrFileNotFound，不重建。
func TestCompleteUpload_AfterResultFileDeleted(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	content := "content"
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.txt"})
	require.NoError(t, err)
	_, bucket, key, _ := fs.parseStorageURI(up.StorageURI)
	_, err = fs.HandlePresignedPut(ctx, bucket, key, strings.NewReader(content), "")
	require.NoError(t, err)
	f, err := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.NoError(t, err)

	require.NoError(t, fs.Delete(ctx, f.ID))
	_, err = fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.ErrorIs(t, err, ErrFileNotFound)

	rec, err := fs.fileDAO.GetByID(ctx, f.ID)
	require.NoError(t, err)
	require.Nil(t, rec, "不得恢复已删除文件")
}

// dropCompleteRespStorage 模拟「分片合并成功，但响应丢失」：CompleteMultipart 成功落盘后返回错误。
type dropCompleteRespStorage struct {
	storage.Storage
	drop bool
}

func (d *dropCompleteRespStorage) CompleteMultipart(ctx context.Context, ref storage.MultipartRef, parts []storage.PartInfo) (*storage.ObjectInfo, error) {
	info, err := d.Storage.CompleteMultipart(ctx, ref, parts)
	if err == nil && d.drop {
		d.drop = false
		return nil, io.ErrUnexpectedEOF
	}
	return info, err
}

// TestCompleteUpload_MergeResponseLost 合并已成功但响应丢失：按任务地址核验最终对象后继续登记。
func TestCompleteUpload_MergeResponseLost(t *testing.T) {
	fs, st := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	wrapped := &dropCompleteRespStorage{Storage: st, drop: true}
	fs.st = wrapped

	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModeMultipart, Name: "big.bin"})
	require.NoError(t, err)
	_, bucket, key, _ := fs.parseStorageURI(up.StorageURI)
	p, err := st.UploadPart(ctx, storage.MultipartRef{Bucket: bucket, Key: key, UploadID: up.MultipartUploadID}, 1, strings.NewReader("data"))
	require.NoError(t, err)

	f, err := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID, Parts: []storage.PartInfo{{PartNumber: 1, ETag: p.ETag}}})
	require.NoError(t, err)
	require.Equal(t, sha256Of("data"), f.ContentHash)

	// 再次完成返回同一 File，不重复建档。
	f2, err := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
	require.NoError(t, err)
	require.Equal(t, f.ID, f2.ID)
}

// TestPresignUploadPart_NotMultipart presigned 任务不支持分片签名。
func TestPresignUploadPart_NotMultipart(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.txt"})
	require.NoError(t, err)
	_, err = fs.PresignUploadPart(ctx, up.ID, 1)
	require.ErrorIs(t, err, ErrUploadModeMismatch)
}

// TestListParts_NotSupported 驱动不支持 ListParts 时返回 ErrNotSupported。
func TestListParts_NotSupported(t *testing.T) {
	fs, _ := newLocalSignedStoreWithStorage(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModeMultipart, Name: "m.bin"})
	require.NoError(t, err)
	// 用一个 caps 不支持 ListParts 的包装。
	fs.st = &noListPartsStorage{Storage: fs.st}
	_, err = fs.ListParts(ctx, up.ID)
	require.ErrorIs(t, err, storage.ErrNotSupported)
}

type noListPartsStorage struct {
	storage.Storage
}

func (n *noListPartsStorage) Caps() storage.Caps {
	c := n.Storage.Caps()
	c.ListParts = false
	return c
}
