package filestore

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUploadByHashLifecycle(t *testing.T) {
	ctx := testCtx()
	fs := newLocalStore(t, t.TempDir())
	hash := sha256Of("data")
	req := UploadByHashRequest{ContentHash: hash, Name: "copy", Size: 4, Scene: "second"}
	f, hit, err := fs.UploadByHash(ctx, req)
	require.NoError(t, err)
	require.False(t, hit)
	require.Nil(t, f)
	original := seedUpload(t, fs, hash, "data", 4)
	req.Size = 5
	_, _, err = fs.UploadByHash(ctx, req)
	require.ErrorIs(t, err, ErrSizeMismatch)
	req.Size = 0
	f, hit, err = fs.UploadByHash(ctx, req)
	require.NoError(t, err)
	require.True(t, hit)
	require.NotEqual(t, original.ID, f.ID)
	require.Equal(t, original.BlobID, f.BlobID)
	require.Equal(t, req.Name, f.Name)
	require.Equal(t, req.Scene, f.Scene)
	require.Equal(t, FileStatusCompleted, f.Status)
	require.Equal(t, int64(4), f.Size)
	// Force the tie-breaker for both lookup paths.
	require.NoError(t, fs.fileDAO.DB(ctx).Model(&fileEntity{}).Where("blob_id = ?", f.BlobID).Update("created_at", time.Unix(1000, 0)).Error)
	found, ok, err := fs.FindByHash(ctx, hash)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, max(f.ID, original.ID), found.ID)
	id, err := fs.FindIDByStorageURI(ctx, f.StorageURI)
	require.NoError(t, err)
	require.Equal(t, found.ID, id)
	require.NoError(t, fs.Delete(ctx, original.ID))
	rc, _, err := fs.Open(ctx, f.ID)
	require.NoError(t, err)
	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	require.Equal(t, "data", string(data))
	require.NoError(t, fs.Delete(ctx, f.ID))
	ok, err = fs.ExistsByHash(ctx, hash)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestPendingAndAbandonedBlob(t *testing.T) {
	ctx := testCtx()
	fs, err := New(newTestDB(t), &mockStorage{}, "bucket", WithAppScope())
	require.NoError(t, err)
	req := CreateMultipartUploadRequest{ContentHash: "wait", Size: 10}
	pending, err := fs.CreateMultipartUpload(ctx, req)
	require.NoError(t, err)
	miss := func() {
		f, ok, err := fs.FindByHash(ctx, req.ContentHash)
		require.NoError(t, err)
		require.False(t, ok)
		require.Nil(t, f)
		_, ok, err = fs.UploadByHash(ctx, UploadByHashRequest{ContentHash: req.ContentHash})
		require.NoError(t, err)
		require.False(t, ok)
	}
	miss()
	_, err = fs.CreateMultipartUpload(ctx, req)
	require.ErrorIs(t, err, ErrUploadInProgress)
	_, err = fs.Upload(ctx, UploadRequest{ContentHash: req.ContentHash, Reader: strings.NewReader("data")})
	require.ErrorIs(t, err, ErrUploadInProgress)
	_, err = fs.RecordUploaded(ctx, RecordUploadedRequest{ContentHash: req.ContentHash, Size: 10, Key: "candidate"})
	require.ErrorIs(t, err, ErrUploadInProgress)
	require.NoError(t, fs.fileDAO.UpdateMap(ctx, pending.ID, map[string]any{"status": FileStatusMerging}))
	miss()
	require.NoError(t, fs.fileDAO.UpdateMap(ctx, pending.ID, map[string]any{"status": FileStatusUploading}))
	require.NoError(t, fs.AbortMultipartUpload(ctx, pending.ID))
	miss()
	f := seedUpload(t, fs, "wait", "data", 10)
	require.NotEqual(t, pending.BlobID, f.BlobID)
	_, hit, err := fs.UploadByHash(testCtxForApp("other"), UploadByHashRequest{ContentHash: "wait"})
	require.NoError(t, err)
	require.False(t, hit)
	_, _, err = fs.UploadByHash(context.Background(), UploadByHashRequest{ContentHash: "wait"})
	require.Error(t, err)
}

func TestConcurrentReferenceChanges(t *testing.T) {
	ctx := testCtx()
	db := newTestDB(t)
	pool, err := db.DB()
	require.NoError(t, err)
	// Each SQLite in-memory connection owns a distinct database.
	pool.SetMaxOpenConns(1)
	fs, err := New(db, &mockStorage{}, "bucket")
	require.NoError(t, err)
	for _, op := range []string{"delete", "complete"} {
		t.Run(op, func(t *testing.T) {
			var change func() error
			if op == "delete" {
				f := seedUpload(t, fs, op, "file", 4)
				change = func() error { return fs.Delete(ctx, f.ID) }
			} else {
				f, err := fs.CreateMultipartUpload(ctx, CreateMultipartUploadRequest{ContentHash: op, Size: 4})
				require.NoError(t, err)
				change = func() error {
					_, e := fs.CompleteMultipartUpload(ctx, CompleteMultipartUploadRequest{ID: f.ID})
					return e
				}
			}
			done := make(chan error, 1)
			go func() { done <- change() }()
			copy, hit, err := fs.UploadByHash(ctx, UploadByHashRequest{ContentHash: op})
			require.NoError(t, <-done)
			require.NoError(t, err)
			if hit {
				_, err = fs.Get(ctx, copy.ID)
				require.NoError(t, err)
			} else {
				require.Nil(t, copy)
			}
			exists, err := fs.ExistsByHash(ctx, op)
			require.NoError(t, err)
			require.Equal(t, hit || op == "complete", exists)
		})
	}
}

func TestOrphanBlobCannotBeReused(t *testing.T) {
	ctx := testCtx()
	fs, err := New(newTestDB(t), &mockStorage{}, "bucket")
	require.NoError(t, err)
	original := seedUpload(t, fs, "orphan", "original", 9)
	require.NoError(t, fs.fileDAO.Delete(ctx, original.ID, ""))
	_, hit, err := fs.UploadByHash(ctx, UploadByHashRequest{ContentHash: "orphan"})
	require.NoError(t, err)
	require.False(t, hit)
	replacement := seedUpload(t, fs, "orphan", "new", 9)
	require.NotEqual(t, original.BlobID, replacement.BlobID)
	require.NotEqual(t, original.StorageURI, replacement.StorageURI)
}
