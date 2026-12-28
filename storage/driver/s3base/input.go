package s3base

import (
	"math"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/morehao/golib/storage"
)

// ---------- 请求构造（抽为纯函数，便于零网络单测参数构造） ----------

func putObjectInput(bucket, key string, o *storage.PutOptions, mode storage.ConditionalWriteMode) *s3.PutObjectInput {
	input := &s3.PutObjectInput{
		Bucket:       aws.String(bucket),
		Key:          aws.String(key),
		ContentType:  strPtr(o.ContentType),
		ContentMD5:   strPtr(o.ContentMD5),
		Metadata:     o.Metadata,
		StorageClass: types.StorageClass(o.StorageClass),
	}
	// 条件写：S3 原生的 If-None-Match:* 由后端原子保证。
	// 不支持该语义的后端必须显式降级，不能静默退化成覆盖写。
	//
	// 仅声明 NativeIfNoneMatch 的后端才下发这个头：VendorHeader 后端（COS/OSS）
	// 用各自的私有头表达同一语义，且对 If-None-Match:* 的反应是**拒绝整个请求**
	// —— OSS 实测回 400 NotImplemented，无条件写也会一起失败。
	if o.IfNotExists && mode == storage.ConditionalWriteNativeIfNoneMatch {
		input.IfNoneMatch = aws.String("*")
	}
	return input
}

func copyObjectInput(srcBucket, srcKey, dstBucket, dstKey string) *s3.CopyObjectInput {
	return &s3.CopyObjectInput{
		Bucket:     aws.String(dstBucket),
		Key:        aws.String(dstKey),
		CopySource: aws.String(copySourceValue(srcBucket, srcKey)),
	}
}

func createMultipartUploadInput(bucket, key string, in storage.CreateMultipartInput) *s3.CreateMultipartUploadInput {
	return &s3.CreateMultipartUploadInput{
		Bucket:       aws.String(bucket),
		Key:          aws.String(key),
		ContentType:  strPtr(in.ContentType),
		Metadata:     in.Metadata,
		StorageClass: types.StorageClass(in.StorageClass),
	}
}

// listObjectsInput 构造 ListObjectsV2Input。
//
// StartAfter 与 ContinuationToken 互斥：同时下发时 S3 语义未定义，
// 因此有 token 时只发 token。maxPage 取自 Caps 声明的后端页大小上限。
func listObjectsInput(bucket, prefix string, o *storage.ListOptions, maxPage int32) *s3.ListObjectsV2Input {
	input := &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(prefix),
	}
	if o.ContinuationToken != "" {
		input.ContinuationToken = aws.String(o.ContinuationToken)
	} else {
		input.StartAfter = strPtr(o.StartAfter)
	}
	if n := clampMaxKeys(o.MaxKeys, maxPage); n > 0 {
		input.MaxKeys = aws.Int32(n)
	}
	if !o.Recursive {
		input.Delimiter = aws.String("/")
	}
	return input
}

// 分批逻辑统一由共享层 storage.DeleteObjectsChunked 提供（含零网络单测），
// 不再在本驱动内各写一份：旧实现完全不分批，超过 1000 个 key 时
// 整个 DeleteObjects 请求会被后端拒绝。

// clampMaxKeys 把 MaxKeys 收敛到后端允许的范围；<=0 表示不下发该字段（用后端默认值）。
// 旧实现直接 int32(o.MaxKeys)，int64 超出 int32 范围时溢出成负数并导致请求被拒。
func clampMaxKeys(n int64, maxPage int32) int32 {
	if n <= 0 {
		return 0
	}
	if maxPage <= 0 {
		// 后端未声明页大小上限：仍需防溢出，超出 int32 时退化为"不下发"。
		if n > math.MaxInt32 {
			return 0
		}
		return int32(n)
	}
	if n > int64(maxPage) {
		return maxPage
	}
	return int32(n)
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func trimETag(etag string) string {
	return strings.Trim(etag, "\"")
}

// quoteETag 把规范化（无引号）的 ETag 还原成 S3 出站要求的带引号形态。
// UploadPart 返回与 CompleteMultipartUpload 回传必须同形态，
// 而契约对外的 ETag 统一无引号，因此只在出站处补回。
func quoteETag(etag string) string {
	etag = trimETag(etag)
	if etag == "" {
		return ""
	}
	return `"` + etag + `"`
}
