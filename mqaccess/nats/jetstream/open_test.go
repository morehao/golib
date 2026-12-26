package jetstream

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	_ "github.com/morehao/golib/glog/driver/zap"
	"github.com/morehao/golib/mqaccess/nats"
	js "github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
)

func TestOpenStreamRejected(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c, h, err := OpenStream(ctx, nil, js.StreamConfig{})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, c)
	require.Nil(t, h)
	_, _, err = OpenStream(context.Background(), nil, js.StreamConfig{})
	require.Error(t, err)
}

func TestOpenStreamIntegration(t *testing.T) {
	url := os.Getenv("NATS_URL")
	if url == "" {
		t.Skip("set NATS_URL to an isolated JetStream server")
	}
	cfg := &nats.Config{Service: "jetstream-test", URL: url, DrainTimeout: time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var suffix [10]byte
	rand.Read(suffix[:])
	name := "TEST_" + hex.EncodeToString(suffix[:])
	stream := js.StreamConfig{Name: name, Subjects: []string{"test." + name}, Storage: js.MemoryStorage}
	first, h, err := OpenStream(ctx, cfg, stream)
	require.NoError(t, err)
	defer func() { require.NoError(t, first.Close()) }()
	defer func() { require.NoError(t, h.DeleteStream(context.Background(), name)) }()
	ack, err := h.Publish(ctx, stream.Subjects[0], []byte("test"), js.WithMsgID("one"))
	require.NoError(t, err)
	require.Equal(t, name, ack.Stream)
	stream.Description = "updated"
	second, other, err := OpenStream(ctx, cfg, stream)
	require.NoError(t, err)
	defer func() { require.NoError(t, second.Close()) }()
	existing, err := other.Stream(ctx, name)
	require.NoError(t, err)
	require.Equal(t, stream.Description, existing.CachedInfo().Config.Description)
	ack, err = other.Publish(ctx, stream.Subjects[0], []byte("test"), js.WithMsgID("one"))
	require.NoError(t, err)
	require.True(t, ack.Duplicate)
	require.NoError(t, second.Close())
	require.True(t, second.Conn().IsClosed())
	bad, err := nats.New(cfg)
	require.NoError(t, err)
	_, err = prepare(ctx, bad, js.StreamConfig{Name: "invalid.name"})
	require.Error(t, err)
	require.True(t, bad.Conn().IsClosed())
	require.False(t, first.Conn().IsClosed())
}
