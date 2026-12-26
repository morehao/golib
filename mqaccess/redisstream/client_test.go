package redisstream

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/morehao/golib/gconstant"
	_ "github.com/morehao/golib/glog/driver/zap"
	"github.com/morehao/golib/gtrace"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newClient(t *testing.T) *Client {
	t.Helper()
	r := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = r.Close() })
	c, err := New(r, &Config{Service: "test"})
	require.NoError(t, err)
	require.Same(t, r, c.Conn())
	return c
}

func TestGroupRoundTrip(t *testing.T) {
	c := newClient(t)
	ctx := context.Background()
	require.NoError(t, c.HealthCheck(ctx))
	require.NoError(t, c.Conn().XGroupCreateMkStream(ctx, "orders", "g", "0").Err())
	read := &redis.XReadGroupArgs{Group: "g", Consumer: "worker", Streams: []string{"orders", ">"}, Block: -1}
	_, err := c.XReadGroup(ctx, read)
	require.ErrorIs(t, err, redis.Nil)

	tid, err := gtrace.NewTraceID()
	require.NoError(t, err)
	sid, err := gtrace.NewSpanID()
	require.NoError(t, err)
	producer := gtrace.ContextWithSpanContext(ctx, gtrace.SpanContext{TraceID: tid, SpanID: sid, Valid: true, Sampled: true})
	producer = context.WithValue(producer, gconstant.KeyAppRequestID, "req")
	values := map[string]any{"request_id": "business"}
	args := &redis.XAddArgs{Stream: "orders", Values: values}
	id, err := c.XAddWithTrace(producer, args)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"request_id": "business"}, args.Values)
	_, err = c.XAdd(producer, &redis.XAddArgs{Stream: "orders", Values: []string{"id", "2"}})
	require.NoError(t, err)
	streams, err := c.XReadGroup(ctx, read)
	require.NoError(t, err)
	require.Len(t, streams, 1)
	msgs := streams[0].Messages
	require.Len(t, msgs, 2)
	require.Equal(t, id, msgs[0].ID)
	require.NotEmpty(t, msgs[0].Values["_mq.traceparent"])
	require.Equal(t, "business", msgs[0].Values["request_id"])
	require.Equal(t, "req", ExtractTrace(ctx, msgs[0]).Value(gconstant.KeyAppRequestID))
	require.Nil(t, ExtractTrace(ctx, msgs[1]).Value(gconstant.KeyAppRequestID))
	require.ElementsMatch(t, []string{"traceparent", "request_id"}, carrier(msgs[0].Values).Keys())
	require.EqualValues(t, 1, c.Conn().XAck(ctx, "orders", "g", id).Val())
	pending, err := c.Conn().XPending(ctx, "orders", "g").Result()
	require.NoError(t, err)
	require.EqualValues(t, 1, pending.Count)
	claimed, _, err := c.Conn().XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream: "orders", Group: "g", Consumer: "backup", Start: "0-0", Count: 10,
	}).Result()
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.Equal(t, msgs[1].ID, claimed[0].ID)
}

func TestErrors(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)
	_, err := New(nil, &Config{Service: "test"})
	require.Error(t, err)
	for _, cfg := range []*Config{nil, {}} {
		_, err = New(c.Conn(), cfg)
		require.Error(t, err)
	}
	for _, v := range []any{nil, []string{"a", "b"}, map[string]any{}, map[string]any{"_mq.request_id": "bad"}} {
		_, err = c.XAddWithTrace(ctx, &redis.XAddArgs{Stream: "orders", Values: v})
		require.Error(t, err)
	}
	_, err = c.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "g", Consumer: "c", Streams: []string{"missing", ">"}, Block: -1})
	require.ErrorContains(t, err, "NOGROUP")
	require.NoError(t, c.Conn().Close())
	require.Error(t, c.HealthCheck(ctx))
	_, err = c.XAdd(ctx, &redis.XAddArgs{Stream: "orders", Values: []string{"a", "b"}})
	require.Error(t, err)
}
