package s3base

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

// presign 结果统一组装：方法、URL、以及**必须原样发送的请求头**。
// SigV4 会把 Content-Type / Content-MD5 / X-Amz-Meta-* 纳入签名
// （出现在 X-Amz-SignedHeaders 中），只把 URL 交给前端会让这些头丢失，
// 服务端随即返回 SignatureDoesNotMatch。SignedHeader 正是为此存在。
func presignedRequest(method, url string, headers http.Header, ttl time.Duration) *storage.PresignedRequest {
	return &storage.PresignedRequest{
		Method:    method,
		URL:       url,
		Headers:   headers,
		ExpiresAt: time.Now().UTC().Add(ttl),
	}
}

func (d *Driver) PresignGetObject(ctx context.Context, bucket, key string, ttl time.Duration, opts ...storage.GetOption) (*storage.PresignedRequest, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(key); err != nil {
		return nil, err
	}
	ttl, err := storage.ResolvePresignTTL(ttl)
	if err != nil {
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
	req, err := d.presign.PresignGetObject(ctx, input, s3.WithPresignExpires(ttl))
	if err != nil {
		return nil, d.wrapErr("PresignGetObject", bucket, key, err)
	}
	return presignedRequest(req.Method, req.URL, req.SignedHeader, ttl), nil
}

func (d *Driver) PresignPutObject(ctx context.Context, bucket, key string, ttl time.Duration, opts ...storage.PutOption) (*storage.PresignedRequest, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(key); err != nil {
		return nil, err
	}
	ttl, err := storage.ResolvePresignTTL(ttl)
	if err != nil {
		return nil, err
	}
	o := &storage.PutOptions{}
	for _, opt := range opts {
		opt(o)
	}
	if o.IfNotExists && d.profile.ConditionalWrite != storage.ConditionalWriteNativeIfNoneMatch {
		return nil, fmt.Errorf("%w: cannot presign conditional PUT for %s", storage.ErrNotSupported, d.name)
	}
	input := putObjectInput(bucket, key, o, d.profile.ConditionalWrite)
	req, err := d.presign.PresignPutObject(ctx, input, s3.WithPresignExpires(ttl))
	if err != nil {
		return nil, d.wrapErr("PresignPutObject", bucket, key, err)
	}
	return presignedRequest(req.Method, req.URL, req.SignedHeader, ttl), nil
}

// PresignUploadPartObject 签发指向 UploadPart 的 SigV4 预签名请求，
// 客户端可直接把分片 PUT 到对象存储，无需经过业务服务。
func (d *Driver) PresignUploadPartObject(ctx context.Context, ref storage.MultipartRef, number int32, ttl time.Duration, opts ...storage.PutOption) (*storage.PresignedRequest, error) {
	if len(opts) > 0 {
		return nil, fmt.Errorf("%w: part presigning does not accept PutOption", storage.ErrNotSupported)
	}
	if err := storage.ValidatePartCount(number, d.Caps()); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateBucket(ref.Bucket); err != nil {
		return nil, err
	}
	if err := pathcheck.ValidateKey(ref.Key); err != nil {
		return nil, err
	}
	if ref.UploadID == "" || number <= 0 {
		return nil, fmt.Errorf("%w: upload_id and part_number are required", storage.ErrInvalidArgument)
	}
	ttl, err := storage.ResolvePresignTTL(ttl)
	if err != nil {
		return nil, err
	}
	input := &s3.UploadPartInput{
		Bucket:     aws.String(ref.Bucket),
		Key:        aws.String(ref.Key),
		UploadId:   aws.String(ref.UploadID),
		PartNumber: aws.Int32(number),
	}
	req, err := d.presign.PresignUploadPart(ctx, input, s3.WithPresignExpires(ttl))
	if err != nil {
		return nil, d.wrapErr("PresignUploadPart", ref.Bucket, ref.Key, err)
	}
	return presignedRequest(req.Method, req.URL, req.SignedHeader, ttl), nil
}
