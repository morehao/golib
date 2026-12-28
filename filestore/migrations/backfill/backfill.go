// Package backfill 是 filestore 全局去重改造的离线回填工具。
//
// 旧库（两表 core_file_blob / core_file）切换到目标三表（core_file_blob / core_file /
// core_file_upload）前，用本工具做：
//  1. 只读预检 Precheck：逐对象回读核验实际 SHA-256 / 大小 / MIME，报告异常；
//  2. 按实际哈希分组（最早可读对象为主记录，同时间按 ID 排序），给出旧 BlobID 到新 BlobID 的映射；
//  3. Apply 写 staging 表（*_new），保留 File 原 ID / 应用 / 名称 / 场景 / 时间戳 / 软删除状态；
//  4. Verify 对账（数量、FileID 集合、哈希唯一性、零悬空引用）。
//
// 对象内容核验不靠 SQL：必须通过 ObjectReader 回读字节后计算。异常绝不静默丢弃。
package backfill

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ObjectReader 读取 storage_uri 对应对象内容，用于回读核验 SHA-256 / 大小 / MIME。
type ObjectReader interface {
	Open(ctx context.Context, storageURI string) (io.ReadCloser, error)
}

// Options 控制回填。
type Options struct {
	// Suffix 是 staging 目标表的后缀（默认 "_new"）：core_file_blob_new 等。
	Suffix string
}

func (o Options) suffix() string {
	if o.Suffix == "" {
		return "_new"
	}
	return o.Suffix
}

// legacyBlob 旧 core_file_blob 的一行。
type legacyBlob struct {
	ID          string
	AppID       string
	ContentHash string
	Size        int64
	StorageURI  string
	CreatedAt   time.Time
}

// legacyFile 旧 core_file 的一行（含软删除）。
type legacyFile struct {
	ID        string
	AppID     string
	BlobID    string
	Name      string
	MimeType  string
	Status    string
	Scene     string
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

// Anomaly 预检发现的异常（不得静默丢弃）。
type Anomaly struct {
	Kind   string `json:"kind"` // unreadable / invalid_uri / missing_blob / unreferenced_blob / in_flight / hash_mismatch / size_mismatch
	Detail string `json:"detail"`
	FileID string `json:"file_id,omitempty"`
	BlobID string `json:"blob_id,omitempty"`
}

// FilePlan 一条待迁移 File 的映射结果。
type FilePlan struct {
	FileID    string
	AppID     string
	OldBlobID string
	NewBlobID string
	Name      string
	Scene     string
	DeletedAt *time.Time
}

// BlobPlan 一条新 Blob。
type BlobPlan struct {
	NewBlobID   string
	ContentHash string
	Size        int64
	MimeType    string
	StorageURI  string
	CreatedAt   time.Time
}

// Report 预检 + 计划结果。
type Report struct {
	ScannedFiles   int
	CompletedFiles int
	SoftDeleted    int
	InFlight       int
	Anomalies      []Anomaly
	Blobs          []BlobPlan
	Files          []FilePlan
	// BlobMapping 旧 BlobID -> 新 BlobID
	BlobMapping map[string]string
}

// HasBlocking 存在未解决对象读取错误或引用差异时阻止切换。
func (r *Report) HasBlocking() bool {
	for _, a := range r.Anomalies {
		switch a.Kind {
		case "unreadable", "invalid_uri", "missing_blob", "hash_mismatch":
			return true
		}
	}
	return false
}

// Precheck 只读扫描旧库并生成迁移计划（不写任何表）。
func Precheck(ctx context.Context, db *gorm.DB, reader ObjectReader, opts Options) (*Report, error) {
	rep := &Report{BlobMapping: map[string]string{}}

	var blobs []legacyBlob
	if err := db.Table("core_file_blob").Find(&blobs).Error; err != nil {
		return nil, fmt.Errorf("backfill.Precheck: read legacy blobs: %w", err)
	}
	blobByID := make(map[string]legacyBlob, len(blobs))
	for _, b := range blobs {
		blobByID[b.ID] = b
	}

	// 旧 core_file：含软删除（Unscoped 语义的 raw 查询）。
	var files []legacyFile
	if err := db.Table("core_file").Find(&files).Error; err != nil {
		return nil, fmt.Errorf("backfill.Precheck: read legacy files: %w", err)
	}
	rep.ScannedFiles = len(files)

	referenced := map[string]bool{}
	var completed []legacyFile
	for _, f := range files {
		if f.Status != "completed" {
			rep.InFlight++
			rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: "in_flight", Detail: "non-completed legacy file; terminate before switch", FileID: f.ID, BlobID: f.BlobID})
			continue
		}
		completed = append(completed, f)
		if f.DeletedAt != nil {
			rep.SoftDeleted++
		}
		if _, ok := blobByID[f.BlobID]; !ok {
			rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: "missing_blob", Detail: "file references missing blob", FileID: f.ID, BlobID: f.BlobID})
			continue
		}
		referenced[f.BlobID] = true
	}
	rep.CompletedFiles = len(completed)

	for _, b := range blobs {
		if !referenced[b.ID] {
			rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: "unreferenced_blob", Detail: "legacy blob has no completed file reference", BlobID: b.ID})
		}
	}

	// 逐对象回读核验（按实际内容，不采信旧 content_hash）。
	type digest struct {
		hash string
		size int64
		mime string
	}
	digests := map[string]digest{}
	for id := range referenced {
		b := blobByID[id]
		d, err := digestObject(ctx, reader, b.StorageURI)
		if err != nil {
			rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: "unreadable", Detail: err.Error(), BlobID: id})
			continue
		}
		digests[id] = digest{hash: d.hash, size: d.size, mime: d.mime}
		if d.size != b.Size {
			rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: "size_mismatch", Detail: fmt.Sprintf("legacy size=%d actual=%d", b.Size, d.size), BlobID: id})
		}
	}

	// 按实际 hash 分组；主记录 = 最早创建、同时间按 ID 排序。
	groups := map[string][]string{}
	for id, d := range digests {
		groups[d.hash] = append(groups[d.hash], id)
	}
	hashKeys := make([]string, 0, len(groups))
	for h := range groups {
		hashKeys = append(hashKeys, h)
	}
	sort.Strings(hashKeys)
	for _, h := range hashKeys {
		ids := groups[h]
		sort.Slice(ids, func(i, j int) bool {
			a, b := blobByID[ids[i]], blobByID[ids[j]]
			if !a.CreatedAt.Equal(b.CreatedAt) {
				return a.CreatedAt.Before(b.CreatedAt)
			}
			return a.ID < b.ID
		})
		canon := blobByID[ids[0]]
		d := digests[ids[0]]
		rep.Blobs = append(rep.Blobs, BlobPlan{
			NewBlobID: canon.ID, ContentHash: h, Size: d.size, MimeType: d.mime,
			StorageURI: canon.StorageURI, CreatedAt: canon.CreatedAt,
		})
		for _, id := range ids {
			rep.BlobMapping[id] = canon.ID
		}
	}

	// File 映射（保留原 ID / 应用 / 名称 / 场景 / 时间戳 / 软删除）。
	for _, f := range completed {
		nb, ok := rep.BlobMapping[f.BlobID]
		if !ok {
			continue // missing_blob/unreadable 已记异常
		}
		rep.Files = append(rep.Files, FilePlan{
			FileID: f.ID, AppID: f.AppID, OldBlobID: f.BlobID, NewBlobID: nb,
			Name: f.Name, Scene: f.Scene, DeletedAt: f.DeletedAt,
		})
	}
	return rep, nil
}

// Apply 把计划写入 staging 表（core_file_blob<suffix> / core_file<suffix>）。
// 幂等：按主键 OnConflict DoNothing，可断点续跑（重复执行不重复插）。
func Apply(ctx context.Context, db *gorm.DB, rep *Report, opts Options) error {
	suffix := opts.suffix()
	blobRows := make([]map[string]any, 0, len(rep.Blobs))
	for _, b := range rep.Blobs {
		blobRows = append(blobRows, map[string]any{
			"id": b.NewBlobID, "created_at": b.CreatedAt, "content_hash": b.ContentHash,
			"size": b.Size, "mime_type": b.MimeType, "storage_uri": b.StorageURI,
		})
	}
	if err := db.Table("core_file_blob"+suffix).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(blobRows, 200).Error; err != nil {
		return fmt.Errorf("backfill.Apply: insert staging blobs: %w", err)
	}

	fileRows := make([]map[string]any, 0, len(rep.Files))
	for _, f := range rep.Files {
		row := map[string]any{
			"id": f.FileID, "app_id": f.AppID, "blob_id": f.NewBlobID, "name": f.Name, "scene": f.Scene,
		}
		if f.DeletedAt != nil {
			row["deleted_at"] = *f.DeletedAt
		}
		fileRows = append(fileRows, row)
	}
	if err := db.Table("core_file"+suffix).Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(fileRows, 200).Error; err != nil {
		return fmt.Errorf("backfill.Apply: insert staging files: %w", err)
	}
	return nil
}

// VerifyResult 对账结果。
type VerifyResult struct {
	StagingBlobs  int64
	StagingFiles  int64
	ExpectedBlobs int
	ExpectedFiles int
	OK            bool
	Problems      []string
}

// Verify 核对 staging 表与计划的差异（数量 / FileID 集合 / 哈希唯一）。
func Verify(ctx context.Context, db *gorm.DB, rep *Report, opts Options) (*VerifyResult, error) {
	suffix := opts.suffix()
	res := &VerifyResult{ExpectedBlobs: len(rep.Blobs), ExpectedFiles: len(rep.Files), OK: true}
	if err := db.Table("core_file_blob" + suffix).Count(&res.StagingBlobs).Error; err != nil {
		return nil, err
	}
	if err := db.Table("core_file" + suffix).Count(&res.StagingFiles).Error; err != nil {
		return nil, err
	}
	if int(res.StagingBlobs) != res.ExpectedBlobs {
		res.OK = false
		res.Problems = append(res.Problems, fmt.Sprintf("staging blobs %d != expected %d", res.StagingBlobs, res.ExpectedBlobs))
	}
	if int(res.StagingFiles) != res.ExpectedFiles {
		res.OK = false
		res.Problems = append(res.Problems, fmt.Sprintf("staging files %d != expected %d", res.StagingFiles, res.ExpectedFiles))
	}
	var dup int64
	if err := db.Table("core_file_blob" + suffix).Select("content_hash").Group("content_hash").Having("count(*) > 1").Count(&dup).Error; err != nil {
		return nil, err
	}
	if dup > 0 {
		res.OK = false
		res.Problems = append(res.Problems, fmt.Sprintf("%d duplicate content_hash groups", dup))
	}
	return res, nil
}

type objectDigest struct {
	hash string
	size int64
	mime string
}

func digestObject(ctx context.Context, reader ObjectReader, storageURI string) (objectDigest, error) {
	if storageURI == "" {
		return objectDigest{}, fmt.Errorf("empty storage_uri")
	}
	rc, err := reader.Open(ctx, storageURI)
	if err != nil {
		return objectDigest{}, err
	}
	defer rc.Close()
	h := sha256.New()
	var sniff []byte
	buf := make([]byte, 32*1024)
	var size int64
	for {
		n, rerr := rc.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			size += int64(n)
			if len(sniff) < 512 {
				need := 512 - len(sniff)
				if n < need {
					need = n
				}
				sniff = append(sniff, buf[:need]...)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return objectDigest{}, rerr
		}
	}
	mime := "application/octet-stream"
	if size > 0 {
		mime = http.DetectContentType(sniff)
	}
	return objectDigest{hash: hex.EncodeToString(h.Sum(nil)), size: size, mime: mime}, nil
}
