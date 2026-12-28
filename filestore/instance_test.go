package filestore

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"github.com/morehao/golib/storage"
	_ "github.com/morehao/golib/storage/driver/local"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func resetSingleton() {
	once = sync.Once{}
	defaultFS = nil
}

func TestSingleton_NotInitialized_Panics(t *testing.T) {
	resetSingleton()
	require.Panics(t, func() { Default() })
}

func TestSingleton_InitAndUse(t *testing.T) {
	resetSingleton()
	db := newTestDB(t)
	st, err := storage.New(storage.DriverLocal, storage.Config{BaseDir: t.TempDir()})
	require.NoError(t, err)
	Init(db, st, "test-bucket")

	fs := Default()
	require.NotNil(t, fs)

	detail, err := Upload(testCtx(), UploadRequest{
		Name:   "a.txt",
		Reader: strings.NewReader("singleton"),
	})
	require.NoError(t, err)
	require.Equal(t, sha256Of("singleton"), detail.ContentHash)

	got, err := Get(testCtx(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, detail.ID, got.ID)
}

func TestSingleton_Init_Idempotent(t *testing.T) {
	resetSingleton()
	db := newTestDB(t)
	Init(db, nil, "test-bucket")
	fs1 := Default()

	Init(db, nil, "other-bucket")
	fs2 := Default()
	require.Same(t, fs1, fs2)
}

func TestSingleton_InitFailure_Panics(t *testing.T) {
	resetSingleton()

	dbfile := filepath.Join(t.TempDir(), "readonly.db")
	createDB, err := gorm.Open(sqlite.Open("sqlite://"+dbfile), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, createDB.Exec("CREATE TABLE placeholder (id INTEGER PRIMARY KEY);").Error)
	sqlDB, err := createDB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	roDB, err := gorm.Open(sqlite.Open("sqlite://"+dbfile+"?mode=ro&cache=shared"), &gorm.Config{})
	require.NoError(t, err)

	require.Panics(t, func() {
		Init(roDB, nil, "test-bucket")
	})
}
