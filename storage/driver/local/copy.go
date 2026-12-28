package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

func (d *driver) CopyObject(ctx context.Context, srcBucket, srcKey, dstBucket, dstKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := pathcheck.ValidateBucket(srcBucket); err != nil {
		return err
	}
	if err := pathcheck.ValidateBucket(dstBucket); err != nil {
		return err
	}
	if err := validateLocalKey(srcKey); err != nil {
		return err
	}
	if err := validateLocalKey(dstKey); err != nil {
		return err
	}

	a := srcBucket + ":" + srcKey
	b := dstBucket + ":" + dstKey
	first, second := sortLocks(a, b)
	unlockFirst := d.keys.Lock(first)
	defer unlockFirst()
	if first != second {
		unlockSecond := d.keys.Lock(second)
		defer unlockSecond()
	}

	srcP := d.dataPath(srcBucket, srcKey)
	meta, err := syncMetaContext(ctx, d.baseDir, srcBucket, srcKey, srcP, "", nil)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", storage.ErrNotFound, srcKey)
		}
		return err
	}
	if a == b {
		return nil
	}
	dir, err := d.stage()
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "object")
	if srcBucket != dstBucket || os.Link(srcP, tmp) != nil {
		in, err := os.Open(srcP)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.Create(tmp)
		if err != nil {
			return err
		}
		_, err = copyStream(ctx, out, in)
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
	}
	return d.publish(ctx, dstBucket, dstKey, tmp, meta)
}
