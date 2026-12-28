package filestore

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// assertServerGeneratedKey 断言 key 符合服务端生成规则：files/<id[:2]>/<id>，
// 且不含调用方提供的任何字符串。
func assertServerGeneratedKey(t *testing.T, key, clientSupplied string) {
	t.Helper()
	require.True(t, strings.HasPrefix(key, objectKeyPrefix), "key 必须带 files/ 前缀: %s", key)
	rest := strings.TrimPrefix(key, objectKeyPrefix)
	parts := strings.SplitN(rest, "/", 2)
	require.Len(t, parts, 2, "key 必须形如 files/<id[:2]>/<id>: %s", key)
	require.Len(t, parts[0], 2)
	require.Len(t, parts[1], 36, "ID 应为 UUID(v7) 字符串: %s", parts[1])
	require.Equal(t, parts[1][:2], parts[0], "目录名必须等于 ID 前两位: %s", key)
	if clientSupplied != "" {
		require.NotContains(t, key, clientSupplied, "客户端字符串不得出现在 key 中")
	}
}

// keyFromURI 从 storage URI 剥出 bucket 之后的 key。
func keyFromURI(uri, bucket string) string {
	prefix := "file:///" + bucket + "/"
	return strings.TrimPrefix(uri, prefix)
}

// TestUpload_ServerGeneratedKey 客户端无法影响对象落点：落库 StorageURI 由服务端生成。
func TestUpload_ServerGeneratedKey(t *testing.T) {
	fs, _ := newCountingStore(t)
	ctx := testCtx()
	first, err := fs.Upload(ctx, UploadRequest{Name: "a.bin", Reader: strings.NewReader("AAAA")})
	require.NoError(t, err)
	second, err := fs.Upload(ctx, UploadRequest{Name: "b.bin", Reader: strings.NewReader("BBBB")})
	require.NoError(t, err)
	k1 := keyFromURI(first.StorageURI, localTestBucket)
	k2 := keyFromURI(second.StorageURI, localTestBucket)
	assertServerGeneratedKey(t, k1, "client-chosen-key")
	assertServerGeneratedKey(t, k2, "b.bin")
	require.NotEqual(t, k1, k2)
}

// TestCreateUpload_ServerGeneratedKey 上传任务的候选 key 同样由服务端生成。
func TestCreateUpload_ServerGeneratedKey(t *testing.T) {
	fs := newLocalSignedStore(t)
	ctx := testCtxForApp("app-a")
	up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModeMultipart, Name: "a.mp4"})
	require.NoError(t, err)
	k := keyFromURI(up.StorageURI, localTestBucket)
	assertServerGeneratedKey(t, k, "a.mp4")
}
