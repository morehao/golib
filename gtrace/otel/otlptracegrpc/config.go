package otlptracegrpc

import "time"

type Config struct {
	Endpoint    string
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
	}
}
