package s3base

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

func (d *Driver) ListObjects(ctx context.Context, bucket, prefix string, opts ...storage.ListOption) (*storage.ListObjectsOutput, error) {
	if err := pathcheck.ValidateBucket(bucket); err != nil {
		return nil, err
	}
	o := &storage.ListOptions{}
	for _, opt := range opts {
		opt(o)
	}
	output, err := d.client.ListObjectsV2(ctx, listObjectsInput(bucket, prefix, o, d.caps.Limits.MaxListPage))
	if err != nil {
		return nil, d.wrapErr("ListObjectsV2", bucket, prefix, err)
	}
	contents := make([]storage.ObjectInfo, 0, len(output.Contents))
	for _, obj := range output.Contents {
		if obj.Key == nil || *obj.Key == "" {
			continue
		}
		storageClass := string(obj.StorageClass)
		contents = append(contents, storage.ObjectInfo{
			Bucket: bucket,
			Key:    aws.ToString(obj.Key),
			// 整对象大小由服务端给出：List 不返回内容，无段长度歧义。
			Size: aws.ToInt64(obj.Size),
			// ETag 必须与 Head/Get 走同一套规范化：S3 返回的 ETag 带引号，
			// 漏掉 trimETag 会让同一对象在 List 与 Head 处报出不同字符串。
			ETag:         trimETag(aws.ToString(obj.ETag)),
			LastModified: aws.ToTime(obj.LastModified).UTC(),
			StorageClass: storageClass,
			Archived:     isArchived(storageClass),
		})
	}
	common := make([]string, 0, len(output.CommonPrefixes))
	for _, p := range output.CommonPrefixes {
		common = append(common, aws.ToString(p.Prefix))
	}
	out := &storage.ListObjectsOutput{
		Contents:       contents,
		CommonPrefixes: common,
		IsTruncated:    aws.ToBool(output.IsTruncated),
	}
	if output.NextContinuationToken != nil {
		out.NextContinuationToken = *output.NextContinuationToken
	}
	return out, nil
}
