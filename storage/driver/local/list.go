package local

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

const defaultListMaxKeys = 1000

// Directories compare as "name/" so that a.txt precedes a/ on every page.
func (d *driver) ListObjects(ctx context.Context, bucket, prefix string, opts ...storage.ListOption) (*storage.ListObjectsOutput, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	o := storage.ListOptions{}
	for _, opt := range opts {
		opt(&o)
	}
	marker := o.ContinuationToken
	if marker == "" {
		marker = o.StartAfter
	}
	if o.MaxKeys <= 0 {
		o.MaxKeys = defaultListMaxKeys
	}
	out := &storage.ListObjectsOutput{}
	root := filepath.Join(d.baseDir, "data", bucket)
	last := ""
	full := func() bool {
		out.IsTruncated = int64(len(out.Contents)+len(out.CommonPrefixes)) >= o.MaxKeys
		if out.IsTruncated {
			out.NextContinuationToken = last
		}
		return out.IsTruncated
	}
	var walk func(string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() {
				name += "/"
			} else if !e.Type().IsRegular() {
				continue
			}
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			key := dir + name
			if strings.HasSuffix(name, "/") {
				if !strings.HasPrefix(prefix, key) && !strings.HasPrefix(key, prefix) {
					continue
				}
				if key <= marker && !strings.HasPrefix(marker, key) {
					continue
				}
				if !o.Recursive && len(key) > len(prefix) {
					if key <= marker {
						continue
					}
					ok, err := hasObject(ctx, filepath.Join(root, filepath.FromSlash(key)))
					if err != nil {
						return err
					}
					if !ok {
						continue
					}
					if full() {
						return nil
					}
					out.CommonPrefixes = append(out.CommonPrefixes, key)
					last = key
					continue
				}
				if err := walk(key); err != nil || out.IsTruncated {
					return err
				}
				continue
			}
			if key <= marker || !strings.HasPrefix(key, prefix) {
				continue
			}
			if full() {
				return nil
			}
			info, err := d.HeadObject(ctx, bucket, key)
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			out.Contents = append(out.Contents, *info)
			last = key
		}
		return nil
	}
	// Only descend through real directories. Never join an unchecked prefix.
	start := ""
	if i := strings.LastIndexByte(prefix, '/'); i >= 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if validateLocalKey(prefix[:i]) != nil {
			return out, nil
		}
		for segment := range strings.SplitSeq(prefix[:i], "/") {
			start += segment + "/"
			fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(start)))
			if os.IsNotExist(err) {
				return out, nil
			}
			if err != nil {
				return nil, err
			}
			if !fi.IsDir() {
				return out, nil
			}
		}
	}
	if err := walk(start); err != nil {
		return nil, err
	}
	return out, nil
}

// Empty directories left by deleted objects do not count as common prefixes.
func hasObject(ctx context.Context, dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(_ string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Type().IsRegular() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found, err
}
