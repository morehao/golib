package local

import (
	"context"
	"crypto/md5"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

// ---------- Base ----------

func (d *driver) PutObject(ctx context.Context, bucket, key string, body io.Reader, opts ...storage.PutOption) (*storage.PutObjectResult, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	if err := validateLocalKey(key); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	o := &storage.PutOptions{}
	for _, opt := range opts {
		opt(o)
	}

	lockKey := bucket + ":" + key
	unlock := d.keys.Lock(lockKey)
	defer unlock()

	dataP := d.dataPath(bucket, key)

	if o.IfNotExists {
		if _, err := os.Stat(dataP); err == nil {
			return nil, storage.ErrAlreadyExists
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}

	dir, err := d.stage()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "object")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	hasher := md5.New()
	_, err = copyStream(ctx, io.MultiWriter(f, hasher), body)
	if err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if o.ContentMD5 != "" {
		actualMD5 := base64.StdEncoding.EncodeToString(hasher.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(actualMD5), []byte(o.ContentMD5)) != 1 {
			return nil, fmt.Errorf("content md5 mismatch")
		}
	}
	meta := &metaFile{ETag: hex.EncodeToString(hasher.Sum(nil)), ContentType: o.ContentType, Metadata: o.Metadata}
	if err := d.publish(ctx, bucket, key, tmp, meta); err != nil {
		return nil, err
	}
	return &storage.PutObjectResult{
		ObjectInfo: *infoFromMeta(bucket, key, meta),
	}, nil
}

// infoFromMeta 是 ObjectInfo 的唯一构造点：所有返回元数据的路径都经此，
// 保证 Bucket/Key/Size/ETag 等字段的语义在本地后端各处一致。
func infoFromMeta(bucket, key string, m *metaFile) *storage.ObjectInfo {
	return &storage.ObjectInfo{
		Bucket:       bucket,
		Key:          key,
		Size:         m.Size,
		ETag:         m.ETag,
		ContentType:  m.ContentType,
		LastModified: m.LastModified,
		Metadata:     m.Metadata,
	}
}

func (d *driver) GetObject(ctx context.Context, bucket, key string, opts ...storage.GetOption) (*storage.GetObjectResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	if err := validateLocalKey(key); err != nil {
		return nil, err
	}
	o := &storage.GetOptions{}
	for _, opt := range opts {
		opt(o)
	}

	lockKey := bucket + ":" + key
	unlock := d.keys.RLock(lockKey)
	defer unlock()

	dataP := d.dataPath(bucket, key)
	meta, err := syncMetaContext(ctx, d.baseDir, bucket, key, dataP, "", nil)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", storage.ErrNotFound, key)
		}
		return nil, err
	}
	// 越界区间与 S3 的 416 InvalidRange 对齐：返回语义化错误而不是空响应体，
	// 否则同一调用在 local 与 S3 上行为分叉，调用方无法写出后端无关的代码。
	if o.ByteRange != nil {
		start, end := o.ByteRange.Start, o.ByteRange.End
		if start < 0 || start >= meta.Size || end < start {
			return nil, fmt.Errorf("%w: range %d-%d, size %d",
				storage.ErrRangeNotSatisfiable, start, end, meta.Size)
		}
		if end >= meta.Size {
			end = meta.Size - 1
		}
		f, err := os.Open(dataP)
		if err != nil {
			return nil, err
		}
		return &storage.GetObjectResult{
			Body:  newRangeReader(f, start, end, meta.Size),
			Info:  *infoFromMeta(bucket, key, meta),
			Range: &storage.RangeInfo{Start: start, End: end},
		}, nil
	}

	f, err := os.Open(dataP)
	if err != nil {
		return nil, err
	}
	return &storage.GetObjectResult{
		Body: f,
		Info: *infoFromMeta(bucket, key, meta),
	}, nil
}

func (d *driver) DeleteObject(ctx context.Context, bucket, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return err
	}
	if err := validateLocalKey(key); err != nil {
		return err
	}
	lockKey := bucket + ":" + key
	unlock := d.keys.Lock(lockKey)
	defer unlock()

	dataP := d.dataPath(bucket, key)
	metaP := metaPath(d.baseDir, bucket, key)

	dataExists := true
	if _, err := os.Stat(dataP); err != nil {
		if os.IsNotExist(err) {
			dataExists = false
		} else {
			return err
		}
	}
	if dataExists {
		if err := os.Remove(dataP); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Remove(metaP + ".attrs"); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(metaP); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (d *driver) DeleteObjects(ctx context.Context, bucket string, keys []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// local 无批量上限，走共享分批逻辑只是为了让"空列表 = no-op"等语义
	// 与其它后端完全一致（而不是各写一份循环）。
	var failures []storage.DeleteFailure
	err := storage.DeleteObjectsChunked(keys, d.Caps().Limits.MaxDeleteBatch, func(batch []string) error {
		for _, k := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := d.DeleteObject(ctx, bucket, k); err != nil {
				failures = append(failures, storage.DeleteFailure{Key: k, Err: err})
			}
		}
		return nil
	})
	if len(failures) > 0 {
		bulk := &storage.BulkDeleteError{Failures: failures}
		if err != nil {
			return errors.Join(bulk, err)
		}
		return bulk
	}
	return err
}

// ---------- Ext ----------

func (d *driver) HeadObject(ctx context.Context, bucket, key string) (*storage.ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	if err := validateLocalKey(key); err != nil {
		return nil, err
	}
	lockKey := bucket + ":" + key
	unlock := d.keys.RLock(lockKey)
	defer unlock()

	dataP := d.dataPath(bucket, key)
	meta, err := syncMetaContext(ctx, d.baseDir, bucket, key, dataP, "", nil)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", storage.ErrNotFound, key)
		}
		return nil, err
	}
	return infoFromMeta(bucket, key, meta), nil
}
