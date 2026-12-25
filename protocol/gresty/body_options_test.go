package gresty

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/morehao/golib/gconstant"
	"github.com/morehao/golib/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBodyLogOptions(t *testing.T) {
	for _, status := range []int{200, 502} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("private-response"))
		}))
		defer srv.Close()
		for _, tc := range []struct {
			opts              []Option
			request, response bool
		}{
			{nil, true, true}, {[]Option{WithoutRequestBodyLog()}, false, true}, {[]Option{WithoutResponseBodyLog()}, true, false}, {[]Option{WithoutRequestBodyLog(), WithoutResponseBodyLog()}, false, false},
		} {
			log := newCaptureLogger()
			c := NewClient(&protocol.HttpClientConfig{Host: srv.URL, Module: "test", Timeout: time.Second}, append(tc.opts, WithLogger(log))...)
			_, err := c.Post(context.Background(), "/", protocol.RequestOption{RequestBody: map[string]string{"text": "private-request"}})
			if status >= 400 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			entries := log.snapshot()
			require.NotEmpty(t, entries)
			entry := entries[len(entries)-1]
			_, req := entry.kvValue(gconstant.KeyHttpRequestBody)
			_, resp := entry.kvValue(gconstant.KeyHttpResponseBody)
			assert.Equal(t, tc.request, req)
			assert.Equal(t, tc.response, resp)
		}
	}
}

func TestWithoutURLLog(t *testing.T) {
	for _, status := range []int{200, 503} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("token") != "private" || r.URL.Query().Get("inline") != "secret" {
				t.Error("query changed")
			}
			w.WriteHeader(status)
		}))
		defer srv.Close()
		log := newCaptureLogger()
		c := NewClient(&protocol.HttpClientConfig{Host: srv.URL, Module: "test"}, WithLogger(log), WithoutURLLog())
		res, _ := c.Get(context.Background(), "/?inline=secret", protocol.RequestOption{RequestBody: map[string]string{"token": "private"}})
		require.NotNil(t, res)
		require.Equal(t, status, res.HttpCode)
		entries := log.snapshot()
		require.NotEmpty(t, entries)
		for _, entry := range entries {
			assert.NotContains(t, entry.kvKeys(), gconstant.KeyUrlQuery)
			assert.NotContains(t, entry.kvKeys(), gconstant.KeyUrlFull)
			assert.Contains(t, entry.kvKeys(), gconstant.KeyHttpResponseStatusCode)
		}
	}
}
