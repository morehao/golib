package s3base

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

// ---------- Base ----------

func (d *Driver) PutObject(ctx context.Context, bucket, key string, body io.Reader, opts ...storage.PutOption) (*storage.PutObjectResult, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(key); err != nil {
		return nil, err
	}
	o := &storage.PutOptions{}
	for _, opt := range opts {
		opt(o)
	}
	// 不支持条件写的后端必须显式拒绝，不得静默退化为覆盖写 —— 那会丢掉
	// 并发去重所依赖的原子性，且故障是"偶发覆盖"而非"报错"，极难排查。
	if o.IfNotExists && d.caps.ConditionalWrite == storage.ConditionalWriteNone {
		return nil, fmt.Errorf("%w: driver %s cannot guarantee conditional write", storage.ErrNotSupported, d.name)
	}
	countingBody, written := newCountingBody(body)
	input := putObjectInput(bucket, key, o, d.profile.ConditionalWrite)
	input.Body = countingBody

	putOpts := make([]func(*s3.Options), 0, 1)
	if o.IfNotExists && d.ifNotExistsS3Opt != nil {
		putOpts = append(putOpts, d.ifNotExistsS3Opt)
	}
	output, err := d.client.PutObject(ctx, input, putOpts...)
	if err != nil {
		return nil, d.wrapErr("PutObject", bucket, key, err)
	}
	etag := trimETag(aws.ToString(output.ETag))
	return &storage.PutObjectResult{
		ObjectInfo: storage.ObjectInfo{
			Bucket: bucket,
			Key:    key,
			// 大小为客户端计数值，见 newCountingBody 的说明。
			Size:        written(),
			ETag:        etag,
			ContentType: o.ContentType,
			// PutObject 响应不返回 LastModified。这里刻意留零值而不是用
			// 本机时间伪造：本机时钟带时区，与其它路径返回的服务端 UTC 时间
			// 不一致，伪造会掩盖"该字段未知"这一事实。需要时调用 HeadObject。
			Metadata:     o.Metadata,
			StorageClass: o.StorageClass,
			VersionID:    aws.ToString(output.VersionId),
		},
	}, nil
}

// parseContentRange 解析 S3 的 ContentRange 形如 "bytes 0-99/1234"。
// 整对象大小只能从这里拿：Range 请求下 ContentLength 是**段**长度，
// 而契约要求 ObjectInfo.Size 恒为整对象大小。
func parseContentRange(v string) (start, end, total int64, ok bool) {
	v = strings.TrimSpace(strings.TrimPrefix(v, "bytes"))
	v = strings.TrimSpace(v)
	rangePart, totalPart, found := strings.Cut(v, "/")
	if !found {
		return 0, 0, 0, false
	}
	startPart, endPart, found := strings.Cut(rangePart, "-")
	if !found {
		return 0, 0, 0, false
	}
	start, err1 := strconv.ParseInt(strings.TrimSpace(startPart), 10, 64)
	end, err2 := strconv.ParseInt(strings.TrimSpace(endPart), 10, 64)
	total, err3 := strconv.ParseInt(strings.TrimSpace(totalPart), 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

// archiveStorageClasses 是需要 restore 才能读取的存储类型。
var archiveStorageClasses = map[string]bool{
	"GLACIER":      true,
	"GLACIER_IR":   true,
	"DEEP_ARCHIVE": true,
	"ARCHIVE":      true, // 部分兼容后端（如 COS）的归档类型
	"COLD":         true,
}

// isArchived 由存储类型判断对象是否需要 restore 才能读。
// 这样做而不是等 GetObject 报 InvalidObjectState，是为了让上层能在
// **发起读取之前**就给出明确提示。
func isArchived(storageClass string) bool {
	return archiveStorageClasses[strings.ToUpper(storageClass)]
}

// s3Checksums 汇总 S3 响应可能返回的各算法校验和字段（全部为指针，nil/空表示未返回）。
// v1.116.0 起 S3 在 Get/Head/CompleteMultipart 响应上新增 MD5/SHA512/XXHASH3/64/128，
// 与既有 CRC32/CRC32C/CRC64NVME/SHA1/SHA256 一起归一到 storage.Checksum。
type s3Checksums struct {
	crc32, crc32c, crc64 *string
	sha1, sha256, sha512 *string
	md5                  *string
	xxh3, xxh64, xxh128  *string
}

// checksumFrom 按"越强越优先"的顺序挑选服务端返回的校验和；都没有时返回 nil
// （而不是空结构体，以免上层以为"有校验和但值为空"）。优先级：SHA512 > SHA256 >
// SHA1 > MD5 > CRC64NVME > CRC32C > CRC32 > XXHASH128 > XXHASH64 > XXHASH3。
func checksumFrom(c s3Checksums) *storage.Checksum {
	switch {
	case aws.ToString(c.sha512) != "":
		return &storage.Checksum{Algorithm: "SHA512", Value: aws.ToString(c.sha512)}
	case aws.ToString(c.sha256) != "":
		return &storage.Checksum{Algorithm: "SHA256", Value: aws.ToString(c.sha256)}
	case aws.ToString(c.sha1) != "":
		return &storage.Checksum{Algorithm: "SHA1", Value: aws.ToString(c.sha1)}
	case aws.ToString(c.md5) != "":
		return &storage.Checksum{Algorithm: "MD5", Value: aws.ToString(c.md5)}
	case aws.ToString(c.crc64) != "":
		return &storage.Checksum{Algorithm: "CRC64NVME", Value: aws.ToString(c.crc64)}
	case aws.ToString(c.crc32c) != "":
		return &storage.Checksum{Algorithm: "CRC32C", Value: aws.ToString(c.crc32c)}
	case aws.ToString(c.crc32) != "":
		return &storage.Checksum{Algorithm: "CRC32", Value: aws.ToString(c.crc32)}
	case aws.ToString(c.xxh128) != "":
		return &storage.Checksum{Algorithm: "XXHASH128", Value: aws.ToString(c.xxh128)}
	case aws.ToString(c.xxh64) != "":
		return &storage.Checksum{Algorithm: "XXHASH64", Value: aws.ToString(c.xxh64)}
	case aws.ToString(c.xxh3) != "":
		return &storage.Checksum{Algorithm: "XXHASH3", Value: aws.ToString(c.xxh3)}
	}
	return nil
}

func (d *Driver) GetObject(ctx context.Context, bucket, key string, opts ...storage.GetOption) (*storage.GetObjectResult, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(key); err != nil {
		return nil, err
	}
	o := &storage.GetOptions{}
	for _, opt := range opts {
		opt(o)
	}
	input := &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	}
	if o.ByteRange != nil {
		input.Range = aws.String(fmt.Sprintf("bytes=%d-%d", o.ByteRange.Start, o.ByteRange.End))
	}
	output, err := d.client.GetObject(ctx, input)
	if err != nil {
		return nil, d.wrapErr("GetObject", bucket, key, err)
	}
	storageClass := string(output.StorageClass)
	info := storage.ObjectInfo{
		Bucket:       bucket,
		Key:          key,
		Size:         aws.ToInt64(output.ContentLength),
		ETag:         trimETag(aws.ToString(output.ETag)),
		ContentType:  aws.ToString(output.ContentType),
		LastModified: aws.ToTime(output.LastModified).UTC(),
		Metadata:     output.Metadata,
		StorageClass: storageClass,
		Archived:     isArchived(storageClass),
		VersionID:    aws.ToString(output.VersionId),
	}
	result := &storage.GetObjectResult{Body: output.Body, Info: info}
	if o.ByteRange != nil {
		// Range 请求下 ContentLength 是段长度，整对象大小只能来自 ContentRange。
		if start, end, total, ok := parseContentRange(aws.ToString(output.ContentRange)); ok {
			result.Range = &storage.RangeInfo{Start: start, End: end}
			result.Info.Size = total
		} else {
			// 后端没回 ContentRange：整对象大小不可知。如实置 -1 而不是
			// 把段长度冒充整对象大小（那正是修复前的行为）。
			result.Info.Size = -1
		}
	}
	return result, nil
}

func (d *Driver) DeleteObject(ctx context.Context, bucket, key string) error {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return err
	}
	if err := pathcheck.ValidateKey(key); err != nil {
		return err
	}
	_, err := d.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	return d.wrapErr("DeleteObject", bucket, key, err)
}

func (d *Driver) DeleteObjects(ctx context.Context, bucket string, keys []string) error {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return err
	}
	if len(keys) == 0 {
		return nil
	}
	for _, k := range keys {
		if err := pathcheck.ValidateKey(k); err != nil {
			return err
		}
	}
	// 分批逻辑由共享层提供（storage.DeleteObjectsChunked），保证与 local 等
	// 其它后端行为一致；批量上限取自 Caps 声明，避免"声明的限制"与
	// "实际分批大小"两处各写一遍而漂移。
	// Quiet=true 让后端只回错误项，省掉 1000 条冗余的成功回执。
	var failures []storage.DeleteFailure
	completed := 0
	err := storage.DeleteObjectsChunked(keys, d.caps.Limits.MaxDeleteBatch, func(batch []string) error {
		objects := make([]types.ObjectIdentifier, len(batch))
		for i, k := range batch {
			objects[i] = types.ObjectIdentifier{Key: aws.String(k)}
		}
		output, err := d.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(bucket),
			Delete: &types.Delete{Objects: objects, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return &storage.DeleteBatchError{
				Unknown: slices.Clone(batch),
				Pending: slices.Clone(keys[completed+len(batch):]),
				Err:     d.wrapErr("DeleteObjects", bucket, "", err),
			}
		}
		completed += len(batch)
		for _, e := range output.Errors {
			failures = append(failures, storage.DeleteFailure{
				Key: aws.ToString(e.Key),
				Err: fmt.Errorf("%s: %s", aws.ToString(e.Code), aws.ToString(e.Message)),
			})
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

func (d *Driver) HeadObject(ctx context.Context, bucket, key string) (*storage.ObjectInfo, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(key); err != nil {
		return nil, err
	}
	output, err := d.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, d.wrapErr("HeadObject", bucket, key, err)
	}
	storageClass := string(output.StorageClass)
	info := &storage.ObjectInfo{
		Bucket:       bucket,
		Key:          key,
		Size:         aws.ToInt64(output.ContentLength),
		ETag:         trimETag(aws.ToString(output.ETag)),
		ContentType:  aws.ToString(output.ContentType),
		LastModified: aws.ToTime(output.LastModified).UTC(),
		StorageClass: storageClass,
		Archived:     isArchived(storageClass),
		VersionID:    aws.ToString(output.VersionId),
		Checksum: checksumFrom(s3Checksums{
			crc32:  output.ChecksumCRC32,
			crc32c: output.ChecksumCRC32C,
			crc64:  output.ChecksumCRC64NVME,
			sha1:   output.ChecksumSHA1,
			sha256: output.ChecksumSHA256,
			sha512: output.ChecksumSHA512,
			md5:    output.ChecksumMD5,
			xxh3:   output.ChecksumXXHASH3,
			xxh64:  output.ChecksumXXHASH64,
			xxh128: output.ChecksumXXHASH128,
		}),
	}
	if output.Metadata != nil {
		info.Metadata = output.Metadata
	}
	return info, nil
}

func (d *Driver) CopyObject(ctx context.Context, srcBucket, srcKey, dstBucket, dstKey string) error {
	if err := pathcheck.ValidateBucket(srcBucket); err != nil {
		return err
	}
	if err := pathcheck.ValidateBucket(dstBucket); err != nil {
		return err
	}
	if err := pathcheck.ValidateKey(srcKey); err != nil {
		return err
	}
	if err := pathcheck.ValidateKey(dstKey); err != nil {
		return err
	}
	_, err := d.client.CopyObject(ctx, copyObjectInput(srcBucket, srcKey, dstBucket, dstKey))
	return d.wrapErr("CopyObject", dstBucket, dstKey, err)
}
