# storage

统一对象存储组件：本地文件系统与 S3 兼容云厂商共用同一套 API，业务侧只依赖接口，
不感知底层是本地盘还是对象存储。

## 支持的驱动

| 驱动 | 注册名 | 说明 |
|---|---|---|
| MinIO / 通用 S3 兼容 | `storage.DriverMinio` | 见 `storage/driver/minio`，配置 `Endpoint` 即可对接 MinIO、AWS S3 或其它 S3 兼容服务 |
| 阿里云 OSS | `storage.DriverOSS` | 见 `storage/driver/oss` |
| 腾讯云 COS | `storage.DriverCOS` | 见 `storage/driver/cos` |
| 火山引擎 TOS | `storage.DriverTOS` | 见 `storage/driver/tos` |
| 七牛云 Kodo | `storage.DriverKodo` | 见 `storage/driver/kodo` |
| 本地文件系统 | `storage.DriverLocal` | 见 `storage/driver/local`，无外部对象存储时由业务服务自己充当对象存储 |

S3 系驱动（minio/oss/cos/tos/kodo）统一内嵌 `s3base.Driver`，新增能力在 `s3base` 实现一次即全部生效。

## 快速开始

```go
import (
    "github.com/morehao/golib/storage"
    _ "github.com/morehao/golib/storage/driver/local" // blank import 触发注册
    _ "github.com/morehao/golib/storage/driver/minio"
)

// 本地磁盘：业务服务自己充当对象存储
st, err := storage.New(storage.DriverLocal, storage.Config{
    BaseDir:    "/var/lib/myapp/storage",
    BaseURL:    "https://api.example.com/files/objects", // 预签名 URL 的前缀
    SignSecret: os.Getenv("STORAGE_SIGN_SECRET"),        // 预签名 HMAC 密钥
})

// S3 兼容云服务：换驱动名与配置即可，业务代码不变
st, err = storage.New(storage.DriverMinio, storage.Config{
    Endpoint:  "s3.amazonaws.com",
    Region:    "ap-east-1",
    AccessKey: os.Getenv("AWS_ACCESS_KEY_ID"),
    SecretKey: os.Getenv("AWS_SECRET_ACCESS_KEY"),
    UseSSL:    true,
})
if err != nil {
    return err
}

// 上传
res, err := st.PutObject(ctx, "mybucket", "dir/a.txt", reader, storage.WithContentType("text/plain"))

// 下载（Body 由调用方 Close）
got, err := st.GetObject(ctx, "mybucket", "dir/a.txt")
defer got.Body.Close()

// 列举（非递归时子目录折叠为 CommonPrefixes）
out, err := st.ListObjects(ctx, "mybucket", "dir/", storage.WithMaxKeys(100))
```

`storage.New` 只按注册名查表，driver 子包必须 blank import，否则返回提示性的错误。

## 配置

`storage.Config` 常用字段：

| 字段 | 说明 |
|---|---|
| `Endpoint` / `Region` / `AccessKey` / `SecretKey` / `UseSSL` | S3 兼容后端连接参数 |
| `BaseDir` | 本地存储根目录（仅 local） |
| `BaseURL` | 对外公共访问基础 URL，同时作为 local 预签名 URL 的前缀 |
| `SignSecret` | 预签名 HMAC-SHA256 密钥；为空时 local 的 `Presign*` 返回 `ErrNotSupported` |
| `MultipartTTL` | 分片会话存活时间（仅 local）；0 用默认 24h，负值关闭自动回收 |
| `Retry.MaxAttempts` | SDK 最大**尝试次数**（非重试次数）；<=0 用 SDK 默认 3 |

各驱动的端点约定：

| 驱动 | `Endpoint` | `Region` |
|---|---|---|
| MinIO | `127.0.0.1:9000`（无 scheme 时按 `UseSSL` 补 http/https） | 任意，如 `us-east-1` |
| 阿里云 OSS | `https://oss-cn-beijing.aliyuncs.com`（须与 bucket 所在地域一致） | 与 endpoint 同地域，如 `oss-cn-beijing` |
| 腾讯云 COS | `https://cos.ap-beijing.myqcloud.com` | 如 `ap-beijing` |
| 火山引擎 TOS | `https://tos-cn-beijing.volces.com` | 如 `cn-beijing` |
| 七牛云 Kodo | `https://s3.<region>.qiniucs.com`，如 `https://s3.cn-north-1.qiniucs.com`（连字符形态 `s3-cn-north-1.qiniucs.com` 同样可用） | 桶所在区域，如 `cn-north-1` |

端点与 bucket 地域不一致时，OSS/COS 会直接拒绝请求（OSS 报 `SecondLevelDomainForbidden`），
因此 `Region` 必须与 `Endpoint` 所在地域一致。OSS 的寻址风格、条件写头、
`DeleteObjects` 的 `Content-MD5`、请求校验和编码等差异全部收敛在
`storage/driver/oss` 的 `ProviderProfile` 里，调用方无需感知。

Kodo 的注意事项（均为 2026-09-22 对 `cn-north-1` 真实端点实测）：

- `Region` 必须与桶所在区域一致，否则回 `400 IncorrectRegion`；错误已映射为
  `storage.ErrInvalidArgument`。
- `bucket` 参数填的是 **S3 空间名**（控制台「空间概览」可查，或 `Get Service` 获取），
  空间名称全局不唯一时七牛会自动生成一个不同的 S3 空间名。
- **不支持匿名访问**：S3 端点对无签名请求一律回 `400 NotSupportAnonymous`，
  对外可访问 URL 必须走预签名或自绑 CDN / 源站域名。
- **不支持条件写**：`WithIfNotExists()` 在本驱动上返回 `ErrNotSupported`（显式拒绝）。
  实测 Kodo 对 `If-None-Match: *` 既不报错也不生效，**会静默覆盖**，因此驱动声明
  `ConditionalWriteNone` 而不是下发该头；需要跨实例去重请在业务层用 DB 唯一约束。
- `WithStorageClass` 取值为 `STANDARD`（默认）/ `LINE` / `INTELLIGENT_TIERING` /
  `GLACIER` / `DEEP_ARCHIVE`；沿用 S3 的 `STANDARD_IA` 会被拒（`400 InvalidStorageClass`）。
- 寻址风格固定 path-style：Kodo 两种风格都支持，但 S3 空间名可能含 `.`，
  virtual-hosted 会遇到通配证书不匹配。

## 核心接口

`Storage = Base + Multipart + Ext`：

- **Base**：`PutObject` / `GetObject` / `DeleteObject` / `DeleteObjects` / `ListObjects`
- **Multipart**：`CreateMultipart` / `UploadPart` / `ListParts` / `CompleteMultipart` / `AbortMultipart`
- **Ext**：`HeadObject` / `CopyObject` / `PresignGetObject` / `PresignPutObject` / `PresignUploadPartObject` / `PathBuilder`

调用方可以单独依赖 `CapabilityProvider`、`ObjectInspector`、`ObjectCopier`、`Presigner` 或 `PathProvider`。

不支持的组合返回 `storage.ErrNotSupported`；错误变量见 `storage/errors.go`，判断一律用 `errors.Is`。

### 列举与分页

`ListObjects` 采用 continuation-token 分页，语义对齐 S3 ListObjectsV2：

```go
var token string
for {
    opts := []storage.ListOption{storage.WithMaxKeys(100)}
    if token != "" {
        opts = append(opts, storage.WithContinuationToken(token))
    }
    out, err := st.ListObjects(ctx, bucket, "logs/", opts...)
    if err != nil {
        return err
    }
    for _, obj := range out.Contents {
        _ = obj.Key
    }
    if !out.IsTruncated {
        break
    }
    token = out.NextContinuationToken
}
```

local 从前缀对应的目录开始，按完整 key 字典序分页，跳过游标之前的无关子树。遍历会读取并排序沿途的目录项，超大单目录仍有内存开销。`MaxKeys` 为 0 时按 1000 处理。
`IsTruncated` 仅在确实还有下一项时为 true，因此不会出现多余的空页往返。

### 路径与 URI

`PathBuilder` 把 `bucket + key` 渲染成对外可访问的路径/URL（S3 支持 path 与 virtual-hosted
两种风格，local 渲染为 HTTP URL 或 `file:///` 绝对路径），`StoragePath` 负责 URI 的生成与解析：

```go
pb := st.PathBuilder()
p := pb.Build("mybucket", "dir/a.txt") // 不会失败，URL 由配置推导
p.Path()                               // 驱动视角的路径
p.URI()                                // s3://mybucket/dir/a.txt 或 file:///mybucket/dir/a.txt
p.PublicURL()                          // 对外可访问 URL（依赖 BaseURL/Endpoint）

p2, err := pb.ParsePublicURL("https://cdn.example.com/dir/a.txt") // 反解回 StoragePath

scheme, bucket, key, err := storage.ParseURI("s3://mybucket/dir/a.txt")
uri := storage.BuildURI(storage.SchemeFile, "mybucket", key) // file:///mybucket/dir/a.txt
```

同一对象两种写法等价：`file:///bucket/key` 与 `file://bucket/key`（bucket 作为 host）。

## 预签名 URL

预签名 URL 的 token 协议只有一份实现：`storage/presign_token.go`。

```
token = base64url(payloadJSON) + "." + base64url(HMAC-SHA256(secret, base64url(payloadJSON)))
```

载荷包含 `key`（`bucket/key` 一起签名）、`op`（`get` / `put` / `put_part`）、`exp`，
分片上传额外绑定 `upload_id` 与 `part_number`（签名覆盖，客户端无法改写）。
校验必须同时比对 URL 上的 `expires` 与载荷中的 `exp`，避免伪造有效期。

```go
url, err := st.PresignPutObject(ctx, bucket, key, 15*time.Minute)
ref := storage.MultipartRef{Bucket: bucket, Key: key, UploadID: uploadID}
partReq, err := st.PresignUploadPartObject(ctx, ref, partNumber, 15*time.Minute)
```

消费端拿到请求后：

```go
payload, err := storage.DecodePresignToken(signSecret, tokenStr, expiresStr)
if err != nil { /* ErrPresignInvalidToken / ErrPresignExpired ... */ }
if payload.Key != storage.PresignTokenKey(bucket, key) { /* ErrPresignKeyMismatch */ }
if payload.Op != storage.PresignOpPutPart { /* ErrPresignOpMismatch */ }
```

云厂商驱动由 SDK 直接签发 SigV4 URL，不经过该 token 协议。

所有内置驱动的分片预签名均不接受 `PutOption`。local 的 GET 和 PUT 预签名也不支持附加选项。
传入这些选项会返回 `ErrNotSupported`。S3 预签名 PUT 支持 StorageClass，仅原生支持 If-None-Match 的驱动允许条件预签名。

## 分片上传

```go
uploadID, err := st.CreateMultipart(ctx, bucket, key, storage.CreateMultipartInput{ContentType: "video/mp4"})
if err != nil { return err }
ref := storage.MultipartRef{Bucket: bucket, Key: key, UploadID: uploadID}
part, err := st.UploadPart(ctx, ref, 1, reader)
if err != nil { return err } // 可重传。放弃时调用 st.AbortMultipart(ctx, ref)
info, err := st.CompleteMultipart(ctx, ref, []storage.PartInfo{*part})
if err != nil { return err }
_ = info
```

local 驱动的行为约定：

- 分片会话元数据（`<BaseDir>/.multipart/<uploadID>/session.json`）与分片数据一起落盘，
  **进程重启后可继续上传**；
- `CompleteMultipart` 校验分片列表（非空、升序、去重、ETag 与上传时记录一致），
  **先发布最终对象再清理分片**，发布失败可重试；
- 超过 `MultipartTTL` 未完成的会话会被机会式回收（创建新会话时限频触发），
  应用也可主动清理：`st.(storage.MultipartCleaner).CleanupExpiredMultipart(ctx, ttl)`。

## local 驱动实现要点

- 对象位于 `<BaseDir>/data/<bucket>/<key>`。key 不允许空路径段、单独的点或双点路径段、反斜杠或尾部斜杠，允许 `a..txt`。
- 写入、复制和合并先在数据目录外暂存，再通过 rename 发布。BaseDir 和数据目录需位于同一文件系统。同桶复制优先使用硬链接，失败时回退到流式复制。
- 元数据缓存位于 `<BaseDir>/meta/<bucket>/<sha1(key)>.json`。新写入的数据另存 `.json.attrs`，缓存丢失或损坏时可恢复业务属性并重新计算 ETag 和大小。旧对象若没有属性文件，丢失缓存后无法恢复自定义属性。
- 同一驱动实例按对象加锁，发布失败时尝试回滚元数据。多个文件的 rename 无法保证跨进程或掉电时的整体原子性。请勿让多个实例同时写同一根目录。
- 分片可以并行传输。每次上传使用独立文件，按会话串行提交 `session.json`。重复上传以最后成功提交为准。完成或中止后的迟到提交会失败。读取时兼容旧版 `part-000N` 文件，新会话不宜回退到旧版本处理。
- 合并时同步计算 ETag。复制和合并在读取之间检查 context 取消信号，阻塞中的单次 Read 需要底层 Reader 自行支持取消。

## 错误模型

| 错误 | 含义 |
|---|---|
| `ErrNotFound` / `ErrAlreadyExists` | 对象不存在 / 已存在 |
| `ErrInvalidArgument` / `ErrInvalidPath` / `ErrInvalidConfig` | 参数、路径、配置非法 |
| `ErrPermission` / `ErrQuotaExceeded` | 权限不足 / 配额超限 |
| `ErrNotSupported` / `ErrCrossBackend` | 驱动不支持 / 不支持跨后端拷贝 |
| `ErrMultipartAborted` | 分片会话已中止或不存在 |
| `ErrPresignInvalidToken` / `ErrPresignExpired` / `ErrPresignKeyMismatch` / `ErrPresignOpMismatch` / `ErrPresignNoSecret` | 预签名 token 校验失败 |

上层 `filestore` 的错误别名到这些变量，`errors.Is` 可跨包使用。

S3 批量删除中断时，使用 `errors.As` 分别提取 `*storage.BulkDeleteError`（已知失败）和 `*storage.DeleteBatchError`。
后者的 `Unknown` 是出错批次，`Pending` 是尚未提交的 key。重试前可先核对结果未知的对象。

## 测试

```bash
# 跳过读取 .env 后访问真实云端的测试
go test -race -skip '^Test(Integration|PresignLive)$' ./storage/... ./filestore/...
go test -race ./storage/driver/local
go test ./storage/driver/local -run '^$' -bench . -benchmem

# 包含真实云端读写和清理，仅使用专用测试桶
go test ./storage/...
```

local 驱动与云厂商共用同一份契约测试（`gtest/storagetest.RunCases` + `StorageCases()`）。
云厂商用例从 `.env` 读取 `STORAGE_<DRIVER>_ENDPOINT/ACCESS_KEY/...`：变量缺失时跳过，
设置为占位值但端点不可达时会失败（例如 `.env` 里的 `STORAGE_MINIO_ENDPOINT=127.0.0.1:9000`
在本地未启动 MinIO 时会让 `TestIntegration` 失败，属预期现象，与代码无关）。
