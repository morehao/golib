package s3base

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

// ---------- Multipart ----------

func (d *Driver) CreateMultipart(ctx context.Context, bucket, key string, in storage.CreateMultipartInput) (string, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return "", err
	}
	if err := pathcheck.ValidateKey(key); err != nil {
		return "", err
	}
	output, err := d.client.CreateMultipartUpload(ctx, createMultipartUploadInput(bucket, key, in))
	if err != nil {
		return "", d.wrapErr("CreateMultipartUpload", bucket, key, err)
	}
	return aws.ToString(output.UploadId), nil
}

func (d *Driver) UploadPart(ctx context.Context, ref storage.MultipartRef, number int32, body io.Reader) (*storage.PartInfo, error) {
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(ref.Key); err != nil {
		return nil, err
	}
	if ref.UploadID == "" {
		return nil, fmt.Errorf("%w: upload_id is required", storage.ErrInvalidArgument)
	}
	if err := storage.ValidatePartCount(number, d.caps); err != nil {
		return nil, err
	}
	// S3 的 UploadPart 响应不含分片大小，与 PutObject 同理：由客户端计数得出。
	countingBody, written := newCountingBody(body)
	output, err := d.client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket:     aws.String(ref.Bucket),
		Key:        aws.String(ref.Key),
		UploadId:   aws.String(ref.UploadID),
		PartNumber: aws.Int32(number),
		Body:       countingBody,
	})
	if err != nil {
		return nil, d.wrapErr("UploadPart", ref.Bucket, ref.Key, err)
	}
	return &storage.PartInfo{
		PartNumber: number,
		ETag:       trimETag(aws.ToString(output.ETag)),
		Size:       written(),
	}, nil
}

// ListParts 列出会话中已成功上传的分片：客户端崩溃后据此续传，
// 不必从零重传。分页语义与 S3 一致，IsTruncated 如实回报 ——
// 一次分片上传最多 10000 片而单页上限 1000，静默截断会让调用方
// 以为"只有 1000 片"。
func (d *Driver) ListParts(ctx context.Context, ref storage.MultipartRef, opts ...storage.ListPartsOption) (*storage.ListPartsOutput, error) {
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(ref.Key); err != nil {
		return nil, err
	}
	if ref.UploadID == "" {
		return nil, fmt.Errorf("%w: upload_id is required", storage.ErrInvalidArgument)
	}
	o := &storage.ListPartsOptions{}
	for _, opt := range opts {
		opt(o)
	}
	input := &s3.ListPartsInput{
		Bucket:   aws.String(ref.Bucket),
		Key:      aws.String(ref.Key),
		UploadId: aws.String(ref.UploadID),
	}
	if o.MaxParts > 0 {
		input.MaxParts = aws.Int32(o.MaxParts)
	}
	if o.PartNumberMarker > 0 {
		input.PartNumberMarker = aws.String(strconv.FormatInt(int64(o.PartNumberMarker), 10))
	}
	output, err := d.client.ListParts(ctx, input)
	if err != nil {
		return nil, d.wrapErr("ListParts", ref.Bucket, ref.Key, err)
	}
	parts := make([]storage.PartInfo, 0, len(output.Parts))
	for _, p := range output.Parts {
		parts = append(parts, storage.PartInfo{
			PartNumber:   aws.ToInt32(p.PartNumber),
			ETag:         trimETag(aws.ToString(p.ETag)),
			Size:         aws.ToInt64(p.Size),
			LastModified: aws.ToTime(p.LastModified).UTC(),
		})
	}
	out := &storage.ListPartsOutput{
		Parts:       parts,
		IsTruncated: aws.ToBool(output.IsTruncated),
	}
	if n, err := strconv.ParseInt(aws.ToString(output.NextPartNumberMarker), 10, 32); err == nil {
		out.NextPartNumberMarker = int32(n)
	}
	return out, nil
}

func (d *Driver) CompleteMultipart(ctx context.Context, ref storage.MultipartRef, parts []storage.PartInfo) (*storage.ObjectInfo, error) {
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(ref.Key); err != nil {
		return nil, err
	}
	if ref.UploadID == "" {
		return nil, fmt.Errorf("%w: upload_id is required", storage.ErrInvalidArgument)
	}
	if err := storage.ValidateParts(parts, d.caps); err != nil {
		return nil, err
	}
	cp := make([]types.CompletedPart, len(parts))
	var total int64
	sizesKnown := true
	for i, p := range parts {
		// S3 要求回传的 ETag 与 UploadPart 返回时形态一致（带引号）。
		// 契约里的 ETag 已规范化（无引号），因此出站前补回。
		cp[i] = types.CompletedPart{
			PartNumber: aws.Int32(p.PartNumber),
			ETag:       aws.String(quoteETag(p.ETag)),
		}
		if p.Size > 0 {
			total += p.Size
		} else {
			sizesKnown = false
		}
	}
	output, err := d.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:          aws.String(ref.Bucket),
		Key:             aws.String(ref.Key),
		UploadId:        aws.String(ref.UploadID),
		MultipartUpload: &types.CompletedMultipartUpload{Parts: cp},
	})
	if err != nil {
		return nil, d.wrapErr("CompleteMultipartUpload", ref.Bucket, ref.Key, err)
	}
	// S3 的 complete 响应只带 ETag / VersionId / Checksum，**不含 Size 与
	// LastModified**。因此这里不伪造这两个字段：
	//   - Size 仅在调用方提供了全部 PartInfo.Size 时才等于各片之和，
	//     否则留 0 表示未知，由上层发一次 HeadObject 取得真值后再与
	//     init 时声明的大小对账。
	//   - 拿得到的是 S3 白送的 ETag，不必再 Head 一次（这正是原先只回 error
	//     而丢弃的字段）。
	info := &storage.ObjectInfo{
		Bucket:    ref.Bucket,
		Key:       ref.Key,
		ETag:      trimETag(aws.ToString(output.ETag)),
		VersionID: aws.ToString(output.VersionId),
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
	if sizesKnown {
		info.Size = total
	}
	return info, nil
}

func (d *Driver) AbortMultipart(ctx context.Context, ref storage.MultipartRef) error {
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return err
	}
	if err := pathcheck.ValidateKey(ref.Key); err != nil {
		return err
	}
	_, err := d.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket:   aws.String(ref.Bucket),
		Key:      aws.String(ref.Key),
		UploadId: aws.String(ref.UploadID),
	})
	return d.wrapErr("AbortMultipartUpload", ref.Bucket, ref.Key, err)
}
