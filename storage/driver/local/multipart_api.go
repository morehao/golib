package local

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

// ---------- Multipart ----------

func (d *driver) CreateMultipart(ctx context.Context, bucket, key string, in storage.CreateMultipartInput) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return "", err
	}
	if err := validateLocalKey(key); err != nil {
		return "", err
	}
	return d.mp.Create(bucket, key, in.ContentType, in.Metadata)
}

func (d *driver) UploadPart(ctx context.Context, ref storage.MultipartRef, number int32, body io.Reader) (*storage.PartInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return nil, err
	}
	if err := validateLocalKey(ref.Key); err != nil {
		return nil, err
	}
	if err := storage.ValidatePartCount(number, d.Caps()); err != nil {
		return nil, err
	}
	if _, err := d.mp.Validate(ref.UploadID, ref.Bucket, ref.Key); err != nil {
		return nil, err
	}
	etag, size, err := d.mp.writePart(ctx, ref.UploadID, int(number), body)
	if err != nil {
		return nil, err
	}
	return &storage.PartInfo{PartNumber: number, ETag: etag, Size: size}, nil
}

func (d *driver) ListParts(ctx context.Context, ref storage.MultipartRef, opts ...storage.ListPartsOption) (*storage.ListPartsOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return nil, err
	}
	if err := validateLocalKey(ref.Key); err != nil {
		return nil, err
	}
	unlock := d.mp.sessions.RLock(ref.UploadID)
	defer unlock()
	o := &storage.ListPartsOptions{}
	for _, opt := range opts {
		opt(o)
	}
	if _, err := d.mp.Validate(ref.UploadID, ref.Bucket, ref.Key); err != nil {
		return nil, err
	}
	all, err := d.mp.ListParts(ctx, ref.UploadID)
	if err != nil {
		return nil, err
	}
	// 与 S3 的 ListParts 分页语义保持一致：按分片号游标取页，并如实回报截断。
	out := &storage.ListPartsOutput{}
	maxParts := int(o.MaxParts)
	if maxParts <= 0 {
		maxParts = len(all)
	}
	for _, p := range all {
		if o.PartNumberMarker > 0 && p.PartNumber <= o.PartNumberMarker {
			continue
		}
		if len(out.Parts) >= maxParts {
			out.IsTruncated = true
			break
		}
		out.Parts = append(out.Parts, p)
	}
	if out.IsTruncated && len(out.Parts) > 0 {
		out.NextPartNumberMarker = out.Parts[len(out.Parts)-1].PartNumber
	}
	return out, nil
}

func (d *driver) CompleteMultipart(ctx context.Context, ref storage.MultipartRef, parts []storage.PartInfo) (*storage.ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return nil, err
	}
	if err := validateLocalKey(ref.Key); err != nil {
		return nil, err
	}
	if err := storage.ValidateParts(parts, d.Caps()); err != nil {
		return nil, err
	}
	unlock := d.mp.sessions.Lock(ref.UploadID)
	defer unlock()

	um, err := d.mp.Validate(ref.UploadID, ref.Bucket, ref.Key)
	if err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp(d.baseDir, ".merge-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	mergeDst := filepath.Join(tmpDir, "obj")
	etag, err := d.mp.merge(ctx, ref.UploadID, mergeDst, parts)
	if err != nil {
		return nil, err
	}
	release := d.keys.Lock(ref.Bucket + ":" + ref.Key)
	defer release()
	meta := &metaFile{ETag: etag, ContentType: um.ContentType, Metadata: um.Metadata}
	if err := d.publish(ctx, ref.Bucket, ref.Key, mergeDst, meta); err != nil {
		return nil, err
	}
	if err := d.mp.Cleanup(ref.UploadID); err != nil {
		return infoFromMeta(ref.Bucket, ref.Key, meta), fmt.Errorf("object published, cleanup: %w", err)
	}
	return infoFromMeta(ref.Bucket, ref.Key, meta), nil
}

func (d *driver) AbortMultipart(ctx context.Context, ref storage.MultipartRef) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return err
	}
	if err := validateLocalKey(ref.Key); err != nil {
		return err
	}
	unlock := d.mp.sessions.Lock(ref.UploadID)
	defer unlock()
	if _, err := d.mp.Validate(ref.UploadID, ref.Bucket, ref.Key); err != nil {
		return err
	}
	return d.mp.Abort(ref.UploadID)
}
