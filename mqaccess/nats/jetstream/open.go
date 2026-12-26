// Package jetstream owns connection setup for applications that manage a
// JetStream stream. Delivery, acknowledgement and retries use the official SDK.
package jetstream

import (
	"context"
	"errors"
	"fmt"

	"github.com/morehao/golib/mqaccess"
	"github.com/morehao/golib/mqaccess/nats"
	js "github.com/nats-io/nats.go/jetstream"
)

// OpenStream connects once and creates or updates the stream with the complete
// caller-supplied configuration. Use nats.New and js.New(client.Conn()) instead
// when the deployment owns stream configuration. The caller closes the returned
// client. Connection and drain timeouts come from cfg; ctx bounds stream setup.
func OpenStream(ctx context.Context, cfg *nats.Config, stream js.StreamConfig, opts ...mqaccess.Option) (*nats.Client, js.JetStream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	client, err := nats.New(cfg, opts...)
	if err != nil {
		return nil, nil, err
	}
	handle, err := prepare(ctx, client, stream)
	if err != nil {
		return nil, nil, err
	}
	return client, handle, nil
}

// prepare takes ownership of the newly opened client on failure.
func prepare(ctx context.Context, client *nats.Client, stream js.StreamConfig) (js.JetStream, error) {
	handle, err := js.New(client.Conn())
	if err == nil {
		_, err = handle.CreateOrUpdateStream(ctx, stream)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("jetstream: prepare stream: %w", err), client.Close())
	}
	return handle, nil
}
