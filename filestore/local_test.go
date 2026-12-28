package filestore

import (
	"testing"

	"github.com/morehao/golib/storage"
	_ "github.com/morehao/golib/storage/driver/local"
	"github.com/stretchr/testify/require"
)

const localTestBucket = "stagebucket"

// newLocalStore 用真实 local driver 建 Store（无 app 隔离）。
func newLocalStore(t *testing.T, dir string) *Store {
	t.Helper()
	st, err := storage.New(storage.DriverLocal, storage.Config{BaseDir: dir})
	require.NoError(t, err)
	fs, err := New(newTestDB(t), st, localTestBucket)
	require.NoError(t, err)
	return fs
}

// TestMaxUploadBytes 默认有上限，且可被 StoreOption 覆盖。
func TestMaxUploadBytes(t *testing.T) {
	dir := t.TempDir()
	def := newLocalStore(t, dir)
	require.Equal(t, defaultMaxUploadBytes, def.MaxUploadBytes())

	st, err := storage.New(storage.DriverLocal, storage.Config{BaseDir: dir})
	require.NoError(t, err)
	fs, err := New(newTestDB(t), st, localTestBucket, WithMaxUploadBytes(2048))
	require.NoError(t, err)
	require.EqualValues(t, 2048, fs.MaxUploadBytes())
}
