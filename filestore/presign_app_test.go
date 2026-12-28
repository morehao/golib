package filestore

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/morehao/golib/storage"
	_ "github.com/morehao/golib/storage/driver/local"
	"github.com/stretchr/testify/require"
)

// newLocalSignedStore 构造带签名密钥与 BaseURL 的 local 驱动 Store（启用 app 隔离）。
func newLocalSignedStore(t *testing.T) *Store {
	t.Helper()
	st, err := storage.New(storage.DriverLocal, storage.Config{
		BaseDir:    t.TempDir(),
		BaseURL:    "http://files.local",
		SignSecret: tokenTestSecret,
	})
	require.NoError(t, err)
	fs, err := New(newTestDB(t), st, localTestBucket, WithAppScope(), WithSignSecret(tokenTestSecret))
	require.NoError(t, err)
	return fs
}

// TestCrossApp_SameContent_SharedBlob 跨 app 上传相同内容：全局去重共享同一 Blob，
// 每个 app 各自一条 File（互不可见）；删除一个 app 的 File 不影响另一个。
func TestCrossApp_SameContent_SharedBlob(t *testing.T) {
	fs := newLocalSignedStore(t)
	content := "identical-bytes"
	ctxA := testCtxForApp("app-a")
	ctxB := testCtxForApp("app-b")

	da, err := fs.Upload(ctxA, UploadRequest{Name: "a.txt", Reader: strings.NewReader(content)})
	require.NoError(t, err)
	db1, err := fs.Upload(ctxB, UploadRequest{Name: "b.txt", Reader: strings.NewReader(content)})
	require.NoError(t, err)

	// 同一 Blob（全局去重），不同 File。
	require.Equal(t, da.BlobID, db1.BlobID, "跨 app 同内容应共享同一个 Blob")
	require.Equal(t, da.StorageURI, db1.StorageURI)
	require.NotEqual(t, da.ID, db1.ID)
	require.Equal(t, "a.txt", da.Name)
	require.Equal(t, "b.txt", db1.Name)
	require.Equal(t, da.MimeType, db1.MimeType)

	// app-a 看不到 app-b 的 File。
	_, err = fs.Get(ctxA, db1.ID)
	require.ErrorIs(t, err, ErrFileNotFound)

	// 删除 app-a 的引用不影响 app-b 的 File 与 Blob。
	require.NoError(t, fs.Delete(ctxA, da.ID))
	gotB, err := fs.Get(ctxB, db1.ID)
	require.NoError(t, err)
	require.Equal(t, da.BlobID, gotB.BlobID)
	blob, err := fs.blobDAO.GetByID(context.Background(), da.BlobID)
	require.NoError(t, err)
	require.NotNil(t, blob)
}

// TestPresign_CrossApp_Rejected 预签名 token 绑 app：跨 app 消费必须被拒绝。
func TestPresign_CrossApp_Rejected(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctxA := testCtxForApp("app-a")
	ctxB := testCtxForApp("app-b")

	detail, err := fs.Upload(ctxA, UploadRequest{Name: "h.txt", Reader: strings.NewReader("hello")})
	require.NoError(t, err)

	presigned, err := fs.PresignGet(ctxA, detail.ID)
	require.NoError(t, err)

	u, err := url.Parse(presigned.URL)
	require.NoError(t, err)
	q := u.Query()
	token := q.Get("token")
	expires := q.Get("expires")
	require.NotEmpty(t, token)
	require.Len(t, strings.Split(token, "."), 4, "token 应携带 app 绑定层: %s", token)

	_, bucket, key, err := fs.parseStorageURI(detail.StorageURI)
	require.NoError(t, err)

	// 同 app 消费：通过。
	payload, err := VerifyPresignedTokenForContext(ctxA, tokenTestSecret, bucket, key, storage.PresignOpGet, token, expires)
	require.NoError(t, err)
	require.Equal(t, storage.PresignOpGet, payload.Op)

	// 跨 app 消费：拒绝。
	_, err = VerifyPresignedTokenForContext(ctxB, tokenTestSecret, bucket, key, storage.PresignOpGet, token, expires)
	require.ErrorIs(t, err, ErrPresignAppMismatch)

	// 无 app 上下文消费：拒绝。
	_, err = VerifyPresignedTokenForContext(context.Background(), tokenTestSecret, bucket, key, storage.PresignOpGet, token, expires)
	require.ErrorIs(t, err, ErrPresignAppMismatch)
}

// TestPresign_TamperApp_Rejected 篡改 token 里的 app 字段必须被拒绝。
func TestPresign_TamperApp_Rejected(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctxA := testCtxForApp("app-a")

	detail, err := fs.Upload(ctxA, UploadRequest{Name: "t.txt", Reader: strings.NewReader("tamper")})
	require.NoError(t, err)
	presigned, err := fs.PresignGet(ctxA, detail.ID)
	require.NoError(t, err)

	u, err := url.Parse(presigned.URL)
	require.NoError(t, err)
	q := u.Query()
	token := q.Get("token")
	expires := q.Get("expires")
	_, bucket, key, err := fs.parseStorageURI(detail.StorageURI)
	require.NoError(t, err)

	segs := strings.Split(token, ".")
	require.Len(t, segs, 4)
	tampered := encodeAppBoundTokenRaw(t, segs[0]+"."+segs[1], "app-b")

	_, err = VerifyPresignedTokenForContext(testCtxForApp("app-b"), tokenTestSecret, bucket, key, storage.PresignOpGet, tampered, expires)
	require.ErrorIs(t, err, ErrPresignAppMismatch, "篡改 app 字段必须因签名不符被拒绝")
}

// encodeAppBoundTokenRaw 只在测试中构造"未按正确 secret 签名"的 token，用于篡改场景。
func encodeAppBoundTokenRaw(t *testing.T, inner, app string) string {
	t.Helper()
	tok, err := encodeAppBoundToken(inner, app, "attacker-unknown-secret")
	require.NoError(t, err)
	return tok
}
