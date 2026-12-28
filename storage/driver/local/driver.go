package local

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morehao/golib/storage"
	"github.com/morehao/golib/storage/driver/internal/pathcheck"
)

func init() {
	storage.RegisterStorage(string(storage.DriverLocal), New)
	storage.RegisterPathBuilder(string(storage.DriverLocal), NewPathBuilder)
}

// Config Local driver 独立配置。
type Config struct {
	BaseDir    string // 本地存储根目录
	BaseURL    string // 对外公共访问基础 URL
	SignSecret string // 预签名 HMAC-SHA256 密钥，为空时预签名操作返回 ErrNotSupported
}

// driver 本地磁盘存储驱动。
type driver struct {
	baseDir    string              // 本地根目录
	baseURL    string              // 对外公共访问基础 URL
	signSecret string              // 预签名 HMAC-SHA256 密钥
	keys       *keyLocks           // key 级别读写锁
	mp         *multipartStore     // 分片上传状态存储
	pb         storage.PathBuilder // 路径构造器
}

var _ storage.Storage = (*driver)(nil)

// Caps 声明 local driver 的能力与限制。
//
// Limits 全为 0，表示无协议限制（单对象体积、分片数、批量删除均不设上限）。
//
// ConditionalWrite 声明为 ProcessLocal 而非 NativeIfNoneMatch：实现是
// "按 key 加锁 + 存在性检查"（见下方 PutObject），只在单进程内原子，
// 多进程/多实例部署下不成立。上层不得据此做跨实例去重。
func (d *driver) Caps() storage.Caps {
	// 预签名能力依赖 signSecret：未配置密钥时三个预签名接口都会返回
	// ErrNotSupported，因此 Caps 必须如实声明为"不支持"。否则上层会先被告知
	// "支持"、再在运行时才拿到 ErrNotSupported，Caps 就失去了意义。
	presign := d.signSecret != ""
	return storage.Caps{
		ConditionalWrite: storage.ConditionalWriteProcessLocal,
		Multipart:        true,
		ListParts:        true, // 从分片文件读取大小与时间（见 multipartStore.ListParts）
		ServerSideCopy:   true, // 用硬链接实现，不产生额外数据副本
		PresignPut:       presign,
		PresignPart:      presign,
		PresignGet:       presign,
		Versioning:       false,
		ByteRange:        true,
	}
}

// NewPathBuilder 返回本地后端的 PathBuilder。
// 它不接受 cfg：StoragePath 只标识对象（bucket/key/scheme/是否本地），
// 磁盘根目录与对外 URL 分别由 driver 的 baseDir / baseURL 承担。
func NewPathBuilder(cfg storage.Config) storage.PathBuilder {
	return &storage.LocalPathBuilder{}
}

func New(cfg storage.Config) (storage.Storage, error) {
	if cfg.BaseDir == "" {
		return nil, fmt.Errorf("%w: BaseDir is required for local driver", storage.ErrInvalidConfig)
	}
	if err := os.MkdirAll(cfg.BaseDir, 0o755); err != nil {
		return nil, err
	}
	pb := NewPathBuilder(cfg)
	return &driver{
		baseDir:    cfg.BaseDir,
		baseURL:    cfg.BaseURL,
		signSecret: cfg.SignSecret,
		keys:       newKeyLocks(),
		mp:         newMultipartStore(cfg.BaseDir, multipartTTL(cfg)),
		pb:         pb,
	}, nil
}

// multipartTTL 解析分片会话存活时间：Config.MultipartTTL 优先，
// 未配置用默认值；显式配置为负值表示关闭自动回收。
func multipartTTL(cfg storage.Config) time.Duration {
	if cfg.MultipartTTL < 0 {
		return -1
	}
	if cfg.MultipartTTL == 0 {
		return defaultMultipartTTL
	}
	return cfg.MultipartTTL
}

// CleanupExpiredMultipart 回收过期分片会话（storage.MultipartCleaner）。
func (d *driver) CleanupExpiredMultipart(ctx context.Context, ttl time.Duration) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if ttl == 0 {
		ttl = d.mp.ttl
	}
	return d.mp.cleanupExpired(ctx, ttl)
}

func validateLocalKey(key string) error {
	if err := pathcheck.ValidateKey(key); err != nil {
		return err
	}
	if key == "." || !fs.ValidPath(key) || !filepath.IsLocal(key) || strings.ContainsAny(key, "\\\x00") {
		return fmt.Errorf("%w: invalid local key %q", storage.ErrInvalidPath, key)
	}
	return nil
}

func (d *driver) dataPath(bucket, key string) string {
	return filepath.Join(d.baseDir, "data", bucket, filepath.FromSlash(key))
}

func (d *driver) PathBuilder() storage.PathBuilder {
	return d.pb
}

func (d *driver) newPath(bucket, key string) storage.StoragePath {
	return d.pb.Build(bucket, key)
}

func sortLocks(a, b string) (first, second string) {
	if a < b {
		return a, b
	}
	return b, a
}
