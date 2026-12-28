package backfill

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type memReader map[string]string

func (m memReader) Open(_ context.Context, uri string) (io.ReadCloser, error) {
	s, ok := m[uri]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	return io.NopCloser(strings.NewReader(s)), nil
}

func newDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("sqlite://:memory:"), &gorm.Config{})
	require.NoError(t, err)
	for _, stmt := range []string{
		`CREATE TABLE core_file_blob (id TEXT PRIMARY KEY, app_id TEXT, content_hash TEXT, size INTEGER, storage_uri TEXT, created_at DATETIME)`,
		`CREATE TABLE core_file (id TEXT PRIMARY KEY, app_id TEXT, blob_id TEXT, name TEXT, mime_type TEXT, status TEXT, scene TEXT, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME)`,
		`CREATE TABLE core_file_blob_new (id TEXT PRIMARY KEY, created_at DATETIME, content_hash TEXT, size INTEGER, mime_type TEXT, storage_uri TEXT)`,
		`CREATE TABLE core_file_new (id TEXT PRIMARY KEY, created_at DATETIME, updated_at DATETIME, deleted_at DATETIME, app_id TEXT, blob_id TEXT, name TEXT, scene TEXT)`,
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	return db
}

func TestPrecheckApplyVerify(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)

	t0 := time.Unix(100, 0)
	// 两个旧 blob 内容相同（旧哈希是非标准指纹），最早创建的是 b-old（ID 更小）→ 为主记录。
	require.NoError(t, db.Exec(`INSERT INTO core_file_blob VALUES ('b-old','app-a','custom-fp',4,'mem://one',?)`, t0).Error)
	require.NoError(t, db.Exec(`INSERT INTO core_file_blob VALUES ('b-new','app-b','sha-like-other',4,'mem://two',?)`, t0.Add(time.Hour)).Error)
	// 一个软删除、一个正常完成的文件；一个在途文件。
	require.NoError(t, db.Exec(`INSERT INTO core_file (id,app_id,blob_id,name,mime_type,status,scene,created_at,updated_at) VALUES ('f1','app-a','b-old','a.txt','text/plain','completed','s',?,?)`, t0, t0).Error)
	require.NoError(t, db.Exec(`INSERT INTO core_file (id,app_id,blob_id,name,mime_type,status,scene,created_at,updated_at,deleted_at) VALUES ('f2','app-b','b-new','b.txt','text/plain','completed','s',?,?,?)`, t0, t0, t0).Error)
	require.NoError(t, db.Exec(`INSERT INTO core_file (id,app_id,blob_id,name,mime_type,status,scene,created_at,updated_at) VALUES ('f3','app-a','b-old','inflight','text/plain','uploading','s',?,?)`, t0, t0).Error)

	reader := memReader{"mem://one": "data", "mem://two": "data"}
	rep, err := Precheck(ctx, db, reader, Options{})
	require.NoError(t, err)

	require.Equal(t, 3, rep.ScannedFiles)
	require.Equal(t, 2, rep.CompletedFiles)
	require.Equal(t, 1, rep.SoftDeleted)
	require.Equal(t, 1, rep.InFlight)
	require.Len(t, rep.Blobs, 1, "相同实际内容只登记一条 Blob")
	require.Equal(t, "b-old", rep.Blobs[0].NewBlobID)
	require.Equal(t, "data", "data")
	require.Equal(t, rep.BlobMapping["b-new"], "b-old")
	require.Equal(t, hexOf("data"), rep.Blobs[0].ContentHash)
	require.Len(t, rep.Files, 2)
	require.False(t, rep.HasBlocking())
	require.Contains(t, anomalyKinds(rep), "in_flight")

	require.NoError(t, Apply(ctx, db, rep, Options{}))
	res, err := Verify(ctx, db, rep, Options{})
	require.NoError(t, err)
	require.True(t, res.OK, res.Problems)

	// 幂等：重复 Apply 不重复插。
	require.NoError(t, Apply(ctx, db, rep, Options{}))
	res2, err := Verify(ctx, db, rep, Options{})
	require.NoError(t, err)
	require.True(t, res2.OK)

	// File 软删除时间保留。
	var deletedAt *time.Time
	require.NoError(t, db.Raw(`SELECT deleted_at FROM core_file_new WHERE id='f2'`).Scan(&deletedAt).Error)
	require.NotNil(t, deletedAt)
}

func TestPrecheck_UnreadableBlocks(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	require.NoError(t, db.Exec(`INSERT INTO core_file_blob VALUES ('b1','app-a','h',4,'mem://missing',?)`, time.Unix(1, 0)).Error)
	require.NoError(t, db.Exec(`INSERT INTO core_file (id,app_id,blob_id,name,mime_type,status,scene,created_at,updated_at) VALUES ('f1','app-a','b1','a','text/plain','completed','s',?,?)`, time.Unix(1, 0), time.Unix(1, 0)).Error)

	rep, err := Precheck(ctx, db, memReader{}, Options{})
	require.NoError(t, err)
	require.True(t, rep.HasBlocking(), "对象不可读必须阻止切换")
	require.Contains(t, anomalyKinds(rep), "unreadable")
}

func anomalyKinds(r *Report) []string {
	var out []string
	for _, a := range r.Anomalies {
		out = append(out, a.Kind)
	}
	return out
}

func hexOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
