package otlptracehttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/morehao/golib/gtrace/otel/internal/exporterutil"
	"github.com/stretchr/testify/assert"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	assert.False(t, cfg.Insecure)
	assert.NotZero(t, cfg.Timeout)
	assert.Equal(t, DefaultURLPath, cfg.URLPath)
}

func TestFactoryEmptyEndpoint(t *testing.T) {
	factory := NewExporterFactory(Config{})
	exporter, err := factory(context.Background())
	assert.Nil(t, exporter)
	assert.NotNil(t, err)
}

func TestFactoryInvalidCompression(t *testing.T) {
	factory := NewExporterFactory(Config{
		Endpoint:    "127.0.0.1:4318",
		Insecure:    true,
		Compression: "br",
	})

	exporter, err := factory(context.Background())
	assert.Nil(t, exporter)
	assert.Error(t, err)
}

func TestFactoryType(t *testing.T) {
	factory := NewExporterFactory(Config{Endpoint: "127.0.0.1:4318", Insecure: true})
	assert.NotNil(t, factory)

	var _ func(context.Context) (sdktrace.SpanExporter, error) = factory
}

type failOnceExporter struct {
	calls int
}

func (e *failOnceExporter) ExportSpans(context.Context, []sdktrace.ReadOnlySpan) error {
	e.calls++
	if e.calls == 1 {
		return errors.New("first export failed")
	}
	return nil
}

func (e *failOnceExporter) Shutdown(context.Context) error {
	return nil
}

func TestDisableOnErrorExporter(t *testing.T) {
	underlying := &failOnceExporter{}
	exporter := exporterutil.NewDisableOnErrorExporter(underlying)
	assert.NotNil(t, exporter)

	err := exporter.ExportSpans(context.Background(), nil)
	assert.NotNil(t, err)
	assert.Equal(t, 1, underlying.calls)

	err = exporter.ExportSpans(context.Background(), nil)
	assert.Nil(t, err)
	assert.Equal(t, 1, underlying.calls)
}

func TestFactoryExportPolicy(t *testing.T) {
	for _, keep := range []bool{false, true} {
		cfg := DefaultConfig()
		cfg.Endpoint = "127.0.0.1:4317"
		cfg.Insecure = true
		cfg.ContinueOnError = keep
		exporter, err := NewExporterFactory(cfg)(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_, direct := exporter.(*otlptrace.Exporter)
		assert.Equal(t, keep, direct)
		assert.NoError(t, exporter.Shutdown(context.Background()))
	}
}

func TestCollectorRecovers(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	ctx := context.Background()
	exporter, err := NewExporterFactory(Config{Endpoint: strings.TrimPrefix(server.URL, "http://"), Insecure: true, ContinueOnError: true})(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { assert.NoError(t, exporter.Shutdown(ctx)) }()
	spans := tracetest.SpanStubs{{Name: "test"}}.Snapshots()
	assert.Error(t, exporter.ExportSpans(ctx, spans))
	assert.NoError(t, exporter.ExportSpans(ctx, spans))
	assert.Equal(t, int32(2), calls.Load())
}
