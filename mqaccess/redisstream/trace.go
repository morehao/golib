package redisstream

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/morehao/golib/gconstant"
	"github.com/morehao/golib/mqaccess"
	"github.com/redis/go-redis/v9"
)

const prefix = "_mq."

type carrier map[string]any

func (v carrier) Get(k string) string { s, _ := v[prefix+k].(string); return s }
func (v carrier) Set(k, s string)     { v[prefix+k] = s }
func (v carrier) Keys() []string {
	var keys []string
	for k := range v {
		if key, ok := strings.CutPrefix(k, prefix); ok {
			keys = append(keys, key)
		}
	}
	return keys
}

// XAddWithTrace 将链路字段写入非空 map[string]any 的副本，保留原始业务字段。
// 以 _mq. 为前缀的字段由本包保留。
func (c *Client) XAddWithTrace(ctx context.Context, a *redis.XAddArgs) (string, error) {
	if a == nil {
		return "", errors.New("redisstream: nil XAddArgs")
	}
	values, ok := a.Values.(map[string]any)
	if !ok || len(values) == 0 {
		return "", errors.New("redisstream: XAddWithTrace requires non-empty map[string]any")
	}
	for k := range values {
		if strings.HasPrefix(k, prefix) {
			return "", errors.New("redisstream: reserved _mq. field")
		}
	}
	args := *a
	fields := maps.Clone(values)
	mqaccess.InjectTrace(ctx, carrier(fields))
	args.Values = fields
	start := time.Now()
	id, err := c.conn.XAdd(ctx, &args).Result()
	c.logger.Record(ctx, "xadd", start, err, gconstant.KeyDbOperationContent, a.Stream)
	return id, err
}

// ExtractTrace 从单条消息还原上下文，也可用于 XAutoClaim 返回的消息。
func ExtractTrace(ctx context.Context, msg redis.XMessage) context.Context {
	return mqaccess.ExtractTrace(ctx, carrier(msg.Values))
}
