package local

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// 暂存目录位于 data/ 外，避免临时文件进入对象列表。
func (d *driver) stage() (string, error) { return os.MkdirTemp(d.baseDir, ".stage-*") }

type contextReader struct {
	ctx context.Context
	src io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

func copyStream(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	n, err := io.Copy(dst, contextReader{ctx, src})
	if err == nil {
		err = ctx.Err()
	}
	return n, err
}

// publish 在目标对象写锁内执行。先更新元数据，数据文件发布失败时恢复原记录。
func (d *driver) publish(ctx context.Context, bucket, key, tmp string, m *metaFile) (err error) {
	dst := d.dataPath(bucket, key)
	if err = os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	fi, err := os.Stat(tmp)
	if err != nil {
		return err
	}
	m.Key = key
	m.Size = fi.Size()
	m.DataSize = fi.Size()
	m.DataMtime = fi.ModTime()
	m.LastModified = time.Now().UTC()
	if m.ContentType == "" {
		m.ContentType = "application/octet-stream"
	}
	if m.Metadata == nil {
		m.Metadata = map[string]string{}
	}
	p := metaPath(d.baseDir, bucket, key)
	if err = os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	// 独立保存无法从文件内容重建的属性。
	attrs, err := json.Marshal(metaFile{Key: key, Metadata: m.Metadata, ContentType: m.ContentType, LastModified: m.LastModified})
	if err != nil {
		return err
	}
	for _, target := range []string{p + ".attrs", p} {
		payload := data
		if target != p {
			payload = attrs
		}
		old, readErr := os.ReadFile(target)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
		if err = atomicWrite(target, payload); err != nil {
			return err
		}
		defer func() {
			if err == nil {
				return
			}
			if readErr == nil {
				err = errors.Join(err, atomicWrite(target, old))
			} else {
				err = errors.Join(err, os.Remove(target))
			}
		}()
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
