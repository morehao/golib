package otlptracehttp

import "time"

const (
	CompressionNone = "none"
	CompressionGzip = "gzip"

	DefaultURLPath = "/v1/traces"
)

type Config struct {
	Endpoint    string
	URLPath     string
	Insecure    bool
	Headers     map[string]string
	Timeout     time.Duration
	Compression string
	// ContinueOnError keeps exporting subsequent batches after an export fails.
	// The zero value preserves the original disable-on-first-error policy.
	ContinueOnError bool
}

func DefaultConfig() Config {
	return Config{
		Insecure: false,
		Timeout:  10 * time.Second,
		URLPath:  DefaultURLPath,
	}
}
