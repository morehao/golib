package filestore

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestGlobalDedup_TwoAppsSameBytes 两个应用以不同名称上传相同字节：
// 一个 Blob、两个 File，名称独立，MIME 一致。
func TestGlobalDedup_TwoAppsSameBytes(t *testing.T) {
	fs := newLocalSignedStore(t)
	content := "same-bytes"
	ctxA := testCtxForApp("app-a")
	ctxB := testCtxForApp("app-b")

	fa, err := fs.Upload(ctxA, UploadRequest{Name: "a.txt", Reader: strings.NewReader(content)})
	require.NoError(t, err)
	fb, err := fs.Upload(ctxB, UploadRequest{Name: "b.txt", Reader: strings.NewReader(content)})
	require.NoError(t, err)

	require.Equal(t, fa.BlobID, fb.BlobID)
	require.NotEqual(t, fa.ID, fb.ID)
	require.Equal(t, "a.txt", fa.Name)
	require.Equal(t, "b.txt", fb.Name)
	require.Equal(t, fa.MimeType, fb.MimeType)
	require.Equal(t, fa.ContentHash, fb.ContentHash)

	// 同 app 可多次引用同一 Blob。
	fa2, err := fs.Upload(ctxA, UploadRequest{Name: "a-copy.txt", Reader: strings.NewReader(content)})
	require.NoError(t, err)
	require.Equal(t, fa.BlobID, fa2.BlobID)
	require.NotEqual(t, fa.ID, fa2.ID)

	var blobs int64
	require.NoError(t, fs.blobDAO.DB(testCtx()).Model(&blobEntity{}).Count(&blobs).Error)
	require.EqualValues(t, 1, blobs, "全局应只有一条 Blob")
}

// TestSameSizeDifferentContent 同大小不同内容：各自独立 Blob。
func TestSameSizeDifferentContent(t *testing.T) {
	fs, _ := newCountingStore(t)
	ctx := testCtx()
	a, err := fs.Upload(ctx, UploadRequest{Name: "a", Reader: strings.NewReader("AAAA")})
	require.NoError(t, err)
	b, err := fs.Upload(ctx, UploadRequest{Name: "b", Reader: strings.NewReader("BBBB")})
	require.NoError(t, err)
	require.NotEqual(t, a.BlobID, b.BlobID)
	require.NotEqual(t, a.ContentHash, b.ContentHash)
	require.Equal(t, a.Size, b.Size)
}

// TestReuse_CreatesNewReference Reuse 以已授权 sourceFileID 创建新 File，复用同一 Blob。
func TestReuse_CreatesNewReference(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctxA := testCtxForApp("app-a")
	src, err := fs.Upload(ctxA, UploadRequest{Name: "src.txt", Reader: strings.NewReader("reuse-me")})
	require.NoError(t, err)

	copied, err := fs.Reuse(ctxA, src.ID, "new-name.txt", "new-scene")
	require.NoError(t, err)
	require.NotEqual(t, src.ID, copied.ID)
	require.Equal(t, src.BlobID, copied.BlobID)
	require.Equal(t, "new-name.txt", copied.Name)
	require.Equal(t, "new-scene", copied.Scene)
	require.Equal(t, src.ContentHash, copied.ContentHash)
}

// TestReuse_CrossAppDenied 仅知道其他应用的 FileID 无法复用。
func TestReuse_CrossAppDenied(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctxA := testCtxForApp("app-a")
	ctxB := testCtxForApp("app-b")
	src, err := fs.Upload(ctxA, UploadRequest{Name: "secret.txt", Reader: strings.NewReader("secret")})
	require.NoError(t, err)

	_, err = fs.Reuse(ctxB, src.ID, "steal.txt", "")
	require.ErrorIs(t, err, ErrFileNotFound)
}

// TestReuse_NotFound source 不存在时 ErrFileNotFound。
func TestReuse_NotFound(t *testing.T) {
	fs := newLocalSignedStore(t)
	_, err := fs.Reuse(testCtxForApp("app-a"), "no-such", "x", "")
	require.ErrorIs(t, err, ErrFileNotFound)
}

// TestRegisterBlob_SizeMismatch 同 content_hash 已登记但大小不一致 → ErrSizeMismatch。
func TestRegisterBlob_SizeMismatch(t *testing.T) {
	fs, _ := newCountingStore(t)
	ctx := testCtx()
	content := "abc"
	hash := sha256Of(content)
	require.NoError(t, fs.blobDAO.Insert(ctx, &blobEntity{
		ContentHash: hash, Size: 999, MimeType: "text/plain", StorageURI: "file:///bucket/x",
	}))
	_, err := fs.Upload(ctx, UploadRequest{Name: "x", Reader: strings.NewReader(content)})
	require.ErrorIs(t, err, ErrSizeMismatch)
}
