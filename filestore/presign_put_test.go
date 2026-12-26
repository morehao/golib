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

// TestPresignPut_ForChosenKey 预签名 PUT URL 可签给任意服务端自选的 key：
// 返回 PUT 请求（Method/URL/Headers/ExpiresAt），token 绑定 bucket/key 与 PUT op；
// 开启 WithAppScope 时 token 还绑 ctx 的 app。
func TestPresignPut_ForChosenKey(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")

	key := "staging/" + "id-1"
	presigned, err := fs.PresignPut(ctx, localTestBucket, key, WithExpires(10*time.Minute))
	require.NoError(t, err)
	require.Equal(t, "PUT", presigned.Method)
	require.NotEmpty(t, presigned.URL)

	u, err := url.Parse(presigned.URL)
	require.NoError(t, err)
	q := u.Query()
	token := q.Get("token")
	expires := q.Get("expires")
	require.NotEmpty(t, token)
	// app 绑定层 + 内层标准 token = 4 段。
	require.Len(t, strings.Split(token, "."), 4)

	payload, err := VerifyPresignedTokenForContext(ctx, tokenTestSecret, localTestBucket, key, storage.PresignOpPut, token, expires)
	require.NoError(t, err)
	require.Equal(t, storage.PresignOpPut, payload.Op)

	// 跨 app 消费被拒。
	_, err = VerifyPresignedTokenForContext(testCtxForApp("app-b"), tokenTestSecret, localTestBucket, key, storage.PresignOpPut, token, expires)
	require.ErrorIs(t, err, ErrPresignAppMismatch)

	// 换成 GET op 校验失败（key 对了但不是 put 的 token）。
	_, err = VerifyPresignedTokenForContext(ctx, tokenTestSecret, localTestBucket, key, storage.PresignOpGet, token, expires)
	require.Error(t, err)
}

// TestPresignPut_RequiresKeyAndApp 缺 key / 缺 app（appScope 开时）必须拒绝。
func TestPresignPut_RequiresKeyAndApp(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")

	_, err := fs.PresignPut(ctx, localTestBucket, "", WithExpires(time.Minute))
	require.ErrorIs(t, err, ErrInvalidArgument)

	_, err = fs.PresignPut(context.Background(), localTestBucket, "staging/x", WithExpires(time.Minute))
	require.Error(t, err, "appScope 开启时缺 app 必须 fail-closed")

	// ttl <= 0 使用协议默认（不报错），ttl 超过上限被拒。
	_, err = fs.PresignPut(ctx, localTestBucket, "staging/y", WithExpires(0))
	require.NoError(t, err)
	_, err = fs.PresignPut(ctx, localTestBucket, "staging/y", WithExpires(8*24*time.Hour))
	require.Error(t, err)
}

// TestRecordUploaded_NewFileAndReuse 已有对象登记：new core_file_blob 指到该对象；
// 同内容再次登记复用 core_file_blob 且不改 storage_uri，但每次新建一条 upload。
func TestRecordUploaded_NewFileAndReuse(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")

	content := "recorded-bytes"
	hash := sha256Of(content)
	key := "candidate/id-1/1"

	d1, err := fs.RecordUploaded(ctx, RecordUploadedRequest{
		Key: key, ContentHash: hash, Size: int64(len(content)), Name: "a.txt", MimeType: "text/plain",
	})
	require.NoError(t, err)
	require.NotEmpty(t, d1.ID)
	require.EqualValues(t, len(content), d1.Size)
	require.Equal(t, hash, d1.ContentHash)
	require.EqualValues(t, FileStatusCompleted, d1.Status)
	require.Contains(t, d1.StorageURI, strings.TrimPrefix(key, "candidate/")) // storage_uri 指向该对象

	// 同内容再次登记：复用 core_file_blob，新建 upload，storage_uri 不变。
	before := d1.BlobID
	d2, err := fs.RecordUploaded(ctx, RecordUploadedRequest{
		Key: "candidate/id-1/2", ContentHash: hash, Size: int64(len(content)), Name: "b.txt",
	})
	require.NoError(t, err)
	require.Equal(t, before, d2.BlobID, "同内容应复用同一个 core_file_blob")
	require.NotEqual(t, d1.ID, d2.ID, "每次登记新建一条 core_file")
	require.Equal(t, d1.StorageURI, d2.StorageURI, "复用 core_file_blob 时不得改其 storage_uri")
}

// TestRecordUploaded_Errors 参数校验与 app 缺失 fail-closed。
func TestRecordUploaded_Errors(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")

	_, err := fs.RecordUploaded(ctx, RecordUploadedRequest{ContentHash: "h", Key: ""})
	require.ErrorIs(t, err, ErrInvalidArgument)
	_, err = fs.RecordUploaded(ctx, RecordUploadedRequest{ContentHash: "", Key: "k"})
	require.ErrorIs(t, err, ErrInvalidArgument)
	_, err = fs.RecordUploaded(ctx, RecordUploadedRequest{ContentHash: "h", Key: "k", Size: 0})
	require.ErrorIs(t, err, ErrInvalidArgument)
	_, err = fs.RecordUploaded(context.Background(), RecordUploadedRequest{ContentHash: "h", Key: "k", Size: 1})
	require.Error(t, err, "appScope 开启时缺 app 必须 fail-closed")
}

// TestRecordUploaded_ThenPresignGet 登记后可由 core_file.id 取预签名 GET，
// 下载到的就是传入 key 指向的对象（读的是最终被引用的那个对象）。
func TestRecordUploaded_ThenPresignGet(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")

	content := "candidate-object-bytes"
	hash := sha256Of(content)
	key := "candidate/id-2/1"

	// 用预签名 PUT 把字节真正写到该 key 上（模拟客户端直传）。
	put, err := fs.PresignPut(ctx, localTestBucket, key, WithExpires(time.Minute))
	require.NoError(t, err)
	u, err := url.Parse(put.URL)
	require.NoError(t, err)
	_, err = fs.HandlePresignedPut(ctx, localTestBucket, key, strings.NewReader(content), "")
	require.NoError(t, err)
	_ = u

	d, err := fs.RecordUploaded(ctx, RecordUploadedRequest{Key: key, ContentHash: hash, Size: int64(len(content)), Name: "c.txt"})
	require.NoError(t, err)

	rc, detail, err := fs.Open(ctx, d.ID)
	require.NoError(t, err)
	defer rc.Close()
	buf := make([]byte, len(content))
	n, _ := rc.Read(buf)
	require.Equal(t, len(content), n)
	require.Equal(t, content, string(buf))
	require.Equal(t, hash, detail.ContentHash)
}

func TestPresignPutBucket(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")
	for bucket, want := range map[string]string{"": localTestBucket, "another-bucket": "another-bucket"} {
		req, err := fs.PresignPut(ctx, bucket, "stage/key")
		require.NoError(t, err)
		u, err := url.Parse(req.URL)
		require.NoError(t, err)
		q := u.Query()
		_, err = VerifyPresignedTokenForContext(ctx, tokenTestSecret, want, "stage/key", storage.PresignOpPut, q.Get("token"), q.Get("expires"))
		require.NoError(t, err)
	}
}
