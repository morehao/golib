// Package redisstream 为 go-redis 的 Redis Streams 收发操作提供日志和链路透传。
package redisstream

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/golib/gconstant"
	"github.com/morehao/golib/mqaccess"
	"github.com/redis/go-redis/v9"
)

// Config 配置 MQ 操作日志。连接参数由调用方在创建 Redis 客户端时设置。
type Config struct {
	Service string
}

// Client 借用 Redis 连接池，关闭连接由调用方负责。
type Client struct {
	conn   *redis.Client
	logger *mqaccess.Logger
}

// New 只初始化日志，连通性可通过 HealthCheck 探测。
func New(conn *redis.Client, cfg *Config, opts ...mqaccess.Option) (*Client, error) {
	if conn == nil {
		return nil, errors.New("redisstream: nil redis client")
	}
	if cfg == nil || cfg.Service == "" {
		return nil, errors.New("redisstream: service is required")
	}
	o := mqaccess.ApplyOptions(opts...)
	// Record ← XAdd / XAddWithTrace / XReadGroup ← 业务调用行。
	l, err := mqaccess.NewLogger(cfg.Service, conn.Options().Addr, o.LoggerConfig(), mqaccess.ResolveCallerSkip(o.CallerSkip(), 2))
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, logger: l}, nil
}

// Conn 返回注入的客户端，供调用方管理消费组、确认和认领消息。
func (c *Client) Conn() *redis.Client { return c.conn }

// HealthCheck 使用 PING 探测连接。
func (c *Client) HealthCheck(ctx context.Context) error { return c.conn.Ping(ctx).Err() }

// XAdd 原样发送，支持 go-redis 的全部 Values 格式。
func (c *Client) XAdd(ctx context.Context, a *redis.XAddArgs) (string, error) {
	if a == nil {
		return "", errors.New("redisstream: nil XAddArgs")
	}
	start := time.Now()
	id, err := c.conn.XAdd(ctx, a).Result()
	c.logger.Record(ctx, "xadd", start, err, gconstant.KeyDbOperationContent, a.Stream)
	return id, err
}

// XReadGroup 按批读取。空轮询仍返回 redis.Nil，但不记为操作失败。
func (c *Client) XReadGroup(ctx context.Context, a *redis.XReadGroupArgs) ([]redis.XStream, error) {
	if a == nil || len(a.Streams) == 0 || len(a.Streams)%2 != 0 {
		return nil, errors.New("redisstream: expected stream names followed by matching IDs")
	}
	start := time.Now()
	streams, err := c.conn.XReadGroup(ctx, a).Result()
	if !errors.Is(err, redis.Nil) {
		c.logger.Record(ctx, "xreadgroup", start, err, gconstant.KeyDbOperationContent, a.Streams[:len(a.Streams)/2], "mq.group", a.Group, "mq.consumer", a.Consumer)
	}
	return streams, err
}
