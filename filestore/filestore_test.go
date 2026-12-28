package filestore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"github.com/morehao/golib/dbaccess/gormplugin"
	"github.com/morehao/golib/storage"
	_ "github.com/morehao/golib/storage/driver/local"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("sqlite://:memory:"), &gorm.Config{})
	require.NoError(t, err)
	return db
}

// testApp 是测试统一使用的业务线标识。
const testApp = "test-app"

func testCtx() context.Context {
	return gormplugin.WithApp(context.Background(), testApp)
}

func testCtxForApp(app string) context.Context {
	return gormplugin.WithApp(context.Background(), app)
}

func sha256Of(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// countingStorage 包一层真实 local driver，记录读取/覆盖/删除次数。
type countingStorage struct {
	storage.Storage
	puts    int
	gets    int
	deletes int
}

func (c *countingStorage) PutObject(ctx context.Context, bucket, key string, body io.Reader, opts ...storage.PutOption) (*storage.PutObjectResult, error) {
	c.puts++
	return c.Storage.PutObject(ctx, bucket, key, body, opts...)
}

func (c *countingStorage) GetObject(ctx context.Context, bucket, key string, opts ...storage.GetOption) (*storage.GetObjectResult, error) {
	c.gets++
	return c.Storage.GetObject(ctx, bucket, key, opts...)
}

func (c *countingStorage) DeleteObject(ctx context.Context, bucket, key string) error {
	c.deletes++
	return c.Storage.DeleteObject(ctx, bucket, key)
}

// newCountingStore 构造带计数 storage 的 Store（无 app 隔离）。
func newCountingStore(t *testing.T) (*Store, *countingStorage) {
	t.Helper()
	base, err := storage.New(storage.DriverLocal, storage.Config{BaseDir: t.TempDir()})
	require.NoError(t, err)
	cs := &countingStorage{Storage: base}
	fs, err := New(newTestDB(t), cs, localTestBucket)
	require.NoError(t, err)
	return fs, cs
}

// uploadContent 上传一段内容并返回 File。
func uploadContent(t *testing.T, fs *Store, ctx context.Context, name, content string) *File {
	t.Helper()
	f, err := fs.Upload(ctx, UploadRequest{Name: name, Reader: strings.NewReader(content)})
	require.NoError(t, err)
	return f
}

func TestNewAutoMigrate(t *testing.T) {
	db := newTestDB(t)
	fs, err := New(db, nil, "test-bucket")
	require.NoError(t, err)
	require.NotNil(t, fs)
	require.True(t, db.Migrator().HasTable(&blobEntity{}))
	require.True(t, db.Migrator().HasTable(&fileEntity{}))
	require.True(t, db.Migrator().HasTable(&uploadEntity{}))
}

func TestUpload_Success(t *testing.T) {
	fs, cs := newCountingStore(t)
	content := "fake-image-data"
	detail, err := fs.Upload(testCtx(), UploadRequest{
		Name:   "photo.jpg",
		Reader: strings.NewReader(content),
	})
	require.NoError(t, err)
	require.NotNil(t, detail)
	require.Equal(t, 1, cs.puts)
	require.Equal(t, sha256Of(content), detail.ContentHash)
	require.Equal(t, int64(len(content)), detail.Size)
	require.Equal(t, "text/plain; charset=utf-8", detail.MimeType)
	require.NotEmpty(t, detail.BlobID)
	require.NotEqual(t, detail.ID, detail.BlobID)
	require.Equal(t, detail.Name, "photo.jpg")
	require.NotContains(t, detail.StorageURI, "photo.jpg", "客户端字符串不得出现在 key 中")
}

func TestUpload_ExpectedHashAndSizeMatch(t *testing.T) {
	fs, _ := newCountingStore(t)
	content := "expected-match"
	detail, err := fs.Upload(testCtx(), UploadRequest{
		ContentHash: sha256Of(content),
		Size:        int64(len(content)),
		Name:        "m.txt",
		Reader:      strings.NewReader(content),
	})
	require.NoError(t, err)
	require.Equal(t, sha256Of(content), detail.ContentHash)
	require.Equal(t, int64(len(content)), detail.Size)
}

func TestUpload_HashMismatch(t *testing.T) {
	fs, _ := newCountingStore(t)
	_, err := fs.Upload(testCtx(), UploadRequest{
		ContentHash: sha256Of("expected-content"),
		Name:        "fake.bin",
		Reader:      strings.NewReader("actual-content"),
	})
	require.ErrorIs(t, err, ErrHashMismatch)

	blob, err := fs.blobDAO.GetByCond(testCtx(), &blobCond{ContentHash: sha256Of("expected-content")})
	require.NoError(t, err)
	require.Nil(t, blob, "校验失败不得登记 Blob")
	files, err := fs.fileDAO.GetListByCond(testCtx(), &fileCond{})
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestUpload_SizeMismatch(t *testing.T) {
	fs, _ := newCountingStore(t)
	_, err := fs.Upload(testCtx(), UploadRequest{
		Size:   999,
		Name:   "s.bin",
		Reader: strings.NewReader("small"),
	})
	require.ErrorIs(t, err, ErrSizeMismatch)
}

func TestUpload_EmptyFile(t *testing.T) {
	fs, _ := newCountingStore(t)
	detail, err := fs.Upload(testCtx(), UploadRequest{Name: "empty.txt", Reader: strings.NewReader("")})
	require.NoError(t, err)
	require.Equal(t, int64(0), detail.Size)
	require.Equal(t, sha256Of(""), detail.ContentHash)
	require.Equal(t, "application/octet-stream", detail.MimeType)
}

func TestUpload_PutObjectError(t *testing.T) {
	st, err := storage.New(storage.DriverLocal, storage.Config{BaseDir: t.TempDir()})
	require.NoError(t, err)
	bfs, err := New(newTestDB(t), &failPutStorage{Storage: st}, "test-bucket")
	require.NoError(t, err)
	_, err = bfs.Upload(testCtx(), UploadRequest{Name: "x.txt", Reader: strings.NewReader("data")})
	require.Error(t, err)
}

type failPutStorage struct{ storage.Storage }

func (f *failPutStorage) PutObject(context.Context, string, string, io.Reader, ...storage.PutOption) (*storage.PutObjectResult, error) {
	return nil, io.ErrUnexpectedEOF
}

func TestGet(t *testing.T) {
	fs, _ := newCountingStore(t)
	created := uploadContent(t, fs, testCtx(), "get.txt", "hello")
	found, err := fs.Get(testCtx(), created.ID)
	require.NoError(t, err)
	require.Equal(t, created.ID, found.ID)
	require.Equal(t, created.StorageURI, found.StorageURI)
	require.Equal(t, created.ContentHash, found.ContentHash)
	require.Equal(t, created.Size, found.Size)
}

func TestGet_NotFound(t *testing.T) {
	fs, _ := newCountingStore(t)
	_, err := fs.Get(testCtx(), "not-exist")
	require.ErrorIs(t, err, ErrFileNotFound)
}

func TestPresignGet_Success(t *testing.T) {
	fs := newLocalSignedStore(t)
	detail := uploadContent(t, fs, testCtxForApp("app-a"), "test.txt", "hello")

	presigned, err := fs.PresignGet(testCtxForApp("app-a"), detail.ID, WithExpires(time.Hour))
	require.NoError(t, err)
	require.NotEmpty(t, presigned.URL)
	require.NotEmpty(t, presigned.Method)
	require.NotNil(t, presigned.Headers)
}

func TestPresignGet_NotFound(t *testing.T) {
	fs := newLocalSignedStore(t)
	_, err := fs.PresignGet(testCtxForApp("app-a"), "not-exist", WithExpires(time.Hour))
	require.ErrorIs(t, err, ErrFileNotFound)
}

func TestDelete(t *testing.T) {
	fs, cs := newCountingStore(t)
	created := uploadContent(t, fs, testCtx(), "del.txt", "bye")
	require.NoError(t, fs.Delete(testCtx(), created.ID))
	_, err := fs.Get(testCtx(), created.ID)
	require.ErrorIs(t, err, ErrFileNotFound)
	require.Equal(t, 0, cs.deletes, "软删除不得调用存储端删除")
}

func TestDelete_NotFound(t *testing.T) {
	fs, _ := newCountingStore(t)
	err := fs.Delete(testCtx(), "not-exist")
	require.ErrorIs(t, err, ErrFileNotFound)
}

// TestDelete_AllReferencesThenReuploadReusesBlob 删除全部引用后再上传：原 BlobID/URI 不变，无物理删除。
func TestDelete_AllReferencesThenReuploadReusesBlob(t *testing.T) {
	fs, cs := newCountingStore(t)
	ctx := testCtx()
	content := "shared-content"
	first := uploadContent(t, fs, ctx, "a.txt", content)
	second, err := fs.Upload(ctx, UploadRequest{Name: "b.txt", Reader: strings.NewReader(content)})
	require.NoError(t, err)
	require.Equal(t, first.BlobID, second.BlobID)

	require.NoError(t, fs.Delete(ctx, first.ID))
	require.NoError(t, fs.Delete(ctx, second.ID))
	blob, err := fs.blobDAO.GetByID(ctx, first.BlobID)
	require.NoError(t, err)
	require.NotNil(t, blob, "删除引用不删除 Blob")
	require.Equal(t, 0, cs.deletes, "不得物理删除对象")

	third := uploadContent(t, fs, ctx, "again.txt", content)
	require.Equal(t, first.BlobID, third.BlobID)
	require.Equal(t, first.StorageURI, third.StorageURI)
}
