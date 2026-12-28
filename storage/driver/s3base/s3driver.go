// Package s3base 基于 aws-sdk-go-v2/service/s3 的统一 S3 driver 实现，
// 供 minio / oss / tos / cos 等 S3 兼容后端共用。
package s3base

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/morehao/golib/storage"
)

const (
	// defaultDriverName 在 profile 未指定 Name 时使用的错误上下文名称。
	defaultDriverName = "s3"
)

// Driver 基于 aws-sdk-go-v2/service/s3 的统一 S3 驱动实现。
type Driver struct {
	client           *s3.Client
	presign          *s3.PresignClient
	region           string
	name             string
	caps             storage.Caps
	profile          ProviderProfile
	pb               storage.PathBuilder
	ifNotExistsS3Opt func(*s3.Options)
}

var _ storage.Storage = (*Driver)(nil)

// Option 为 s3base.New 提供可选配置。
type Option func(*options)

type options struct {
	profile *ProviderProfile
	s3Opts  []func(*s3.Options)
}

// WithProfile 注入供应商差异表。这是 s3base 认识具体供应商的唯一入口：
// 共享基类里不允许再出现任何厂商名或厂商分支。
func WithProfile(p ProviderProfile) Option {
	return func(o *options) {
		o.profile = &p
	}
}

// WithS3Options 传入 aws 原生 S3 客户端选项，供测试注入或一次性调优使用。
// 供应商差异应写进 ProviderProfile，而不是走这个口子。
func WithS3Options(s3Opts ...func(*s3.Options)) Option {
	return func(o *options) {
		o.s3Opts = append(o.s3Opts, s3Opts...)
	}
}

// normalizeEndpoint 补全 endpoint 的 scheme。
//
// aws-sdk-go-v2 要求 BaseEndpoint 是完整 URI；只给 "host:port" 会在签名阶段报
// "resolve endpoint: Custom endpoint ... was not a valid URI"。
// useSSL 仅在 endpoint 未带 scheme 时用于选择 http/https。
func normalizeEndpoint(endpoint string, useSSL bool) (string, error) {
	if endpoint == "" {
		return "", fmt.Errorf("%w: Endpoint is required", storage.ErrInvalidConfig)
	}
	if strings.Contains(endpoint, "://") {
		u, err := url.Parse(endpoint)
		if err != nil {
			return "", fmt.Errorf("%w: invalid Endpoint %q: %v", storage.ErrInvalidConfig, endpoint, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return "", fmt.Errorf("%w: Endpoint scheme %q must be http or https", storage.ErrInvalidConfig, u.Scheme)
		}
		return endpoint, nil
	}
	scheme := "http"
	if useSSL {
		scheme = "https"
	}
	return scheme + "://" + endpoint, nil
}

func New(cfg storage.Config, pb storage.PathBuilder, opts ...Option) (storage.Storage, error) {
	o := &options{}
	for _, opt := range opts {
		opt(o)
	}
	if o.profile == nil {
		return nil, fmt.Errorf("%w: ProviderProfile is required", storage.ErrInvalidConfig)
	}
	profile := *o.profile
	if profile.Name == "" {
		profile.Name = defaultDriverName
	}
	// VendorHeader 模式必须真的带上那个头，否则条件写会静默退化为覆盖写。
	if profile.ConditionalWrite == storage.ConditionalWriteVendorHeader && profile.ConditionalWriteOption == nil {
		return nil, fmt.Errorf("%w: ConditionalWrite=VendorHeader requires ConditionalWriteOption", storage.ErrInvalidConfig)
	}
	if cfg.AccessKey == "" {
		return nil, fmt.Errorf("%w: AccessKey is required", storage.ErrInvalidConfig)
	}
	if cfg.Region == "" {
		return nil, fmt.Errorf("%w: Region is required", storage.ErrInvalidConfig)
	}
	endpoint, err := normalizeEndpoint(cfg.Endpoint, cfg.UseSSL)
	if err != nil {
		return nil, err
	}
	loadOpts := []func(*config.LoadOptions) error{
		config.WithRegion(cfg.Region),
		config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		),
	}
	if cfg.Retry.MaxAttempts > 0 {
		// ADR-6：让重试次数成为真实生效的配置项，而不是一个被静默忽略的字段。
		// SDK v2 的 MaxAttempts 是"尝试次数"（v1 的 maxRetries 是"重试次数"），
		// 语义已在 storage.RetryConfig 上写明。
		loadOpts = append(loadOpts, config.WithRetryMaxAttempts(cfg.Retry.MaxAttempts))
	}
	awsCfg, err := config.LoadDefaultConfig(context.Background(), loadOpts...)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", storage.ErrInvalidConfig, err)
	}
	client := s3.NewFromConfig(awsCfg, func(c *s3.Options) {
		c.BaseEndpoint = aws.String(endpoint)
		// 寻址风格来自 profile 数据，不再靠嗅探 endpoint 里的厂商域名。
		c.UsePathStyle = profile.ForcePathStyle
		for _, apiOpt := range profile.APIOptions {
			c.APIOptions = append(c.APIOptions, apiOpt)
		}
		// 供应商固有的 s3.Options 差异先于调用方/测试的覆盖应用，
		// 保证调用方仍可在此基础上做一次性调优。
		for _, s3OptFn := range profile.S3Options {
			s3OptFn(c)
		}
		for _, s3OptFn := range o.s3Opts {
			s3OptFn(c)
		}
	})
	d := &Driver{
		client:  client,
		presign: s3.NewPresignClient(client),
		region:  cfg.Region,
		name:    profile.Name,
		caps:    profile.caps(),
		profile: profile,
		pb:      pb,
	}
	if profile.ConditionalWrite == storage.ConditionalWriteVendorHeader {
		d.ifNotExistsS3Opt = profile.ConditionalWriteOption
	}
	return d, nil
}

// Caps 声明本 driver 的能力与协议硬限制，数据来自 ProviderProfile。
func (d *Driver) Caps() storage.Caps {
	return d.caps
}

// PathBuilder 返回当前 driver 使用的 PathBuilder，调用方可用于 Build。
func (d *Driver) PathBuilder() storage.PathBuilder {
	return d.pb
}

func (d *Driver) newPath(bucket, key string) storage.StoragePath {
	return d.pb.Build(bucket, key)
}

// newPath 供 PathBuilder 的调用方渲染 URI；ObjectInfo 不再承载 StoragePath，
// 那属于"展示/持久化"层，不应混进协议原生元数据。

// wrapErr 把 SDK 错误转成带协议上下文的 storage.OpError。
//
// 保留 Op/Code/Status/RequestID 是为了排障（提工单需要 request id）；
// 分类走 s3ErrorKind 表，使调用方能用 errors.Is(err, storage.ErrNotFound)
// 这类与后端无关的判断。
func (d *Driver) wrapErr(op, bucket, key string, err error) error {
	if err == nil {
		return nil
	}
	// 上下文取消/超时是调用方主动放弃，不是后端故障：原样返回，
	// 避免被上层当成 S3 错误记录或重试。
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	// 已分类过的错误不再包装（例如 pathcheck 返回的 sentinel）。
	var existing *storage.OpError
	if errors.As(err, &existing) {
		return err
	}
	f := inspectS3Err(err, d.profile.ErrorCodeKind)
	if f.op != "" {
		op = f.op
	}
	return &storage.OpError{
		Driver:    d.name,
		Op:        op,
		Bucket:    bucket,
		Key:       key,
		Kind:      f.kind,
		Code:      f.code,
		Status:    f.status,
		RequestID: f.requestID,
		Err:       err,
	}
}
