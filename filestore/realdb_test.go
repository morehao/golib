package filestore

import (
	"strings"
	"sync"
	"testing"

	"github.com/morehao/golib/gtest/dbtest"
	"github.com/morehao/golib/storage"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newLocalSignedStoreWithStorageDB(t *testing.T, db *gorm.DB) (*Store, storage.Storage) {
	t.Helper()
	st, err := storage.New(storage.DriverLocal, storage.Config{
		BaseDir:    t.TempDir(),
		BaseURL:    "http://files.local",
		SignSecret: tokenTestSecret,
	})
	require.NoError(t, err)
	fs, err := New(db, st, localTestBucket, WithAppScope(), WithSignSecret(tokenTestSecret))
	require.NoError(t, err)
	return fs, st
}

func newRealDBStore(t *testing.T, d dbtest.Dialect) *Store {
	t.Helper()
	db := dbtest.New(t, d, "filestore_globaldedup_"+string(d))
	fs, _ := newLocalSignedStoreWithStorageDB(t, db)
	return fs
}

// TestRealDB_ConcurrentUploadSameContent 真库并发上传相同内容：只产生一条 Blob，每次成功上传都有独立 File。
func TestRealDB_ConcurrentUploadSameContent(t *testing.T) {
	for _, d := range []dbtest.Dialect{dbtest.MySQL, dbtest.Postgres} {
		d := d
		t.Run(string(d), func(t *testing.T) {
			fs := newRealDBStore(t, d)
			ctx := testCtxForApp("app-a")
			content := "concurrent-bytes"
			const n = 8

			var wg sync.WaitGroup
			errs := make([]error, n)
			for i := 0; i < n; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					_, errs[i] = fs.Upload(ctx, UploadRequest{Name: "f.txt", Reader: strings.NewReader(content)})
				}(i)
			}
			wg.Wait()
			var ok int
			for _, err := range errs {
				if err == nil {
					ok++
				}
			}
			require.Equal(t, n, ok, "并发上传都应成功（唯一键竞争后读取获胜记录重试）")

			var blobs int64
			require.NoError(t, fs.blobDAO.DB(ctx).Model(&blobEntity{}).Count(&blobs).Error)
			require.EqualValues(t, 1, blobs, "相同内容只应有一条 Blob")
			var files int64
			require.NoError(t, fs.fileDAO.DB(ctx).Model(&fileEntity{}).Count(&files).Error)
			require.EqualValues(t, n, files, "每次成功上传都有独立 File")
		})
	}
}

// TestRealDB_CompleteUploadIdempotent 真库并发完成同一任务：最多生成一份 File。
func TestRealDB_CompleteUploadIdempotent(t *testing.T) {
	for _, d := range []dbtest.Dialect{dbtest.MySQL, dbtest.Postgres} {
		d := d
		t.Run(string(d), func(t *testing.T) {
			fs := newRealDBStore(t, d)
			ctx := testCtxForApp("app-a")
			up, err := fs.CreateUpload(ctx, CreateUploadRequest{Mode: UploadModePresigned, Name: "p.txt"})
			require.NoError(t, err)
			_, bucket, key, err := fs.parseStorageURI(up.StorageURI)
			require.NoError(t, err)
			_, err = fs.HandlePresignedPut(ctx, bucket, key, strings.NewReader("complete-data"), "")
			require.NoError(t, err)

			var wg sync.WaitGroup
			type res struct {
				f   *File
				err error
			}
			out := make([]res, 8)
			for i := range out {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					f, e := fs.CompleteUpload(ctx, CompleteUploadRequest{ID: up.ID})
					out[i] = res{f, e}
				}(i)
			}
			wg.Wait()

			var files int64
			require.NoError(t, fs.fileDAO.DB(ctx).Model(&fileEntity{}).Count(&files).Error)
			require.EqualValues(t, 1, files, "同一任务最多生成一份 File")

			// 至少有一个成功，成功的都指向同一个 File。
			var gotID string
			var succeeded int
			for _, r := range out {
				if r.err == nil {
					succeeded++
					if gotID == "" {
						gotID = r.f.ID
					}
					require.Equal(t, gotID, r.f.ID)
				}
			}
			require.GreaterOrEqual(t, succeeded, 1)
		})
	}
}
