package filestore

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/morehao/golib/storage"
	"github.com/stretchr/testify/require"
)

// TestPresignPut_ForUpload 预签名直传任务签发的 PUT URL：token 绑定候选 key 与 put op，
// 开启 WithAppScope 时 token 还绑 ctx 的 app。
func TestPresignPut_ForUpload(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.bin"})
	require.NoError(t, err)

	presigned, err := fs.PresignPut(ctx, up.ID, WithExpires(10*time.Minute))
	require.NoError(t, err)
	require.Equal(t, "PUT", presigned.Method)
	require.NotEmpty(t, presigned.URL)

	u, err := url.Parse(presigned.URL)
	require.NoError(t, err)
	q := u.Query()
	token := q.Get("token")
	expires := q.Get("expires")
	require.NotEmpty(t, token)
	require.Len(t, strings.Split(token, "."), 4, "app 绑定层 + 内层标准 token = 4 段")

	_, bucket, key, err := fs.parseStorageURI(up.StorageURI)
	require.NoError(t, err)
	payload, err := VerifyPresignedTokenForContext(ctx, tokenTestSecret, bucket, key, storage.PresignOpPut, token, expires)
	require.NoError(t, err)
	require.Equal(t, storage.PresignOpPut, payload.Op)

	// 跨 app 消费被拒。
	_, err = VerifyPresignedTokenForContext(testCtxForApp("app-b"), tokenTestSecret, bucket, key, storage.PresignOpPut, token, expires)
	require.ErrorIs(t, err, ErrPresignAppMismatch)

	// 换 op 校验失败。
	_, err = VerifyPresignedTokenForContext(ctx, tokenTestSecret, bucket, key, storage.PresignOpGet, token, expires)
	require.Error(t, err)
}

// TestPresignPut_Errors 缺 app / 非直传任务 / 跨 app 任务都必须拒绝。
func TestPresignPut_Errors(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")

	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.bin"})
	require.NoError(t, err)

	_, err = fs.PresignPut(context.Background(), up.ID)
	require.Error(t, err, "appScope 开启时缺 app 必须 fail-closed")

	_, err = fs.PresignPut(testCtxForApp("app-b"), up.ID)
	require.ErrorIs(t, err, ErrUploadNotFound, "跨 app 任务不可见")

	mp, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModeMultipart, Name: "m.bin"})
	require.NoError(t, err)
	_, err = fs.PresignPut(ctx, mp.ID)
	require.ErrorIs(t, err, ErrUploadModeMismatch)
}

// TestPresignPut_Expired 过期任务签发被拒并置为 expired。
func TestPresignPut_Expired(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.bin"})
	require.NoError(t, err)
	require.NoError(t, fs.uploadDAO.UpdateMap(ctx, up.ID, map[string]any{"expires_at": time.Now().Add(-time.Minute)}))
	_, err = fs.PresignPut(ctx, up.ID)
	require.ErrorIs(t, err, ErrUploadExpired)
	got, err := fs.GetUpload(ctx, up.ID)
	require.NoError(t, err)
	require.Equal(t, UploadStatusExpired, got.Status)
}
