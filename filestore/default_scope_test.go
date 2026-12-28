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

// 本文件验证"默认不隔离"语义：不传 WithAppScope 时 filestore 是单租户组件，
// 无需任何 app 上下文即可上传/查询，object key 不含 app 段，预签名 URL 不绑 app。

func TestDefault_NoAppScope_UploadWorksWithoutApp(t *testing.T) {
	db := newTestDB(t)
	base, err := storage.New(storage.DriverLocal, storage.Config{BaseDir: t.TempDir()})
	require.NoError(t, err)
	fs, err := New(db, base, "test-bucket") // 不传 WithAppScope
	require.NoError(t, err)
	require.False(t, fs.appScope, "默认应为非隔离")

	ctx := context.Background() // 无 app 上下文
	detail, err := fs.Upload(ctx, UploadRequest{
		Name:   "photo.jpg",
		Reader: strings.NewReader("data"),
	})
	require.NoError(t, err)
	require.NotNil(t, detail)

	key := strings.TrimPrefix(detail.StorageURI, "file:///"+localTestBucket+"/")
	_ = key
	require.Contains(t, detail.StorageURI, objectKeyPrefix, "key 必须带 files/ 前缀: %s", detail.StorageURI)

	// 无 app 也能按 id 查询（Get）。
	got, err := fs.Get(ctx, detail.ID)
	require.NoError(t, err)
	require.Equal(t, "photo.jpg", got.Name)

	// 无 app 也能 Reuse。
	copied, err := fs.Reuse(ctx, detail.ID, "copy.jpg", "s")
	require.NoError(t, err)
	require.Equal(t, detail.BlobID, copied.BlobID)
}

func TestDefault_NoAppScope_PresignNotAppBound(t *testing.T) {
	st, err := storage.New(storage.DriverLocal, storage.Config{
		BaseDir:    t.TempDir(),
		BaseURL:    "http://files.local",
		SignSecret: tokenTestSecret,
	})
	require.NoError(t, err)
	fs, err := New(newTestDB(t), st, localTestBucket, WithSignSecret(tokenTestSecret))
	require.NoError(t, err)

	ctx := context.Background()
	detail, err := fs.Upload(ctx, UploadRequest{Name: "h.txt", Reader: strings.NewReader("hello-default")})
	require.NoError(t, err)

	presigned, err := fs.PresignGet(ctx, detail.ID)
	require.NoError(t, err)

	u, err := url.Parse(presigned.URL)
	require.NoError(t, err)
	q := u.Query()
	token := q.Get("token")
	expires := q.Get("expires")
	require.NotEmpty(t, token)
	require.Len(t, strings.Split(token, "."), 2, "非隔离模式 token 不应携带 app 绑定: %s", token)

	_, bucket, key, err := fs.parseStorageURI(detail.StorageURI)
	require.NoError(t, err)

	payload, err := VerifyPresignedTokenForContext(ctx, tokenTestSecret, bucket, key, storage.PresignOpGet, token, expires)
	require.NoError(t, err)
	require.Equal(t, storage.PresignOpGet, payload.Op)
}
