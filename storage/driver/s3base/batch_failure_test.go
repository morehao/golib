package s3base

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morehao/golib/gtest/storagetest"
	"github.com/morehao/golib/storage"
)

func TestDeleteBatchesPreserveFailures(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		if calls.Add(1) == 1 {
			io.WriteString(w, "<DeleteResult><Error><Key>a</Key><Code>AccessDenied</Code></Error></DeleteResult>")
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, "<Error><Code>InvalidRequest</Code></Error>")
	}))
	defer srv.Close()
	d, err := New(storage.Config{Endpoint: srv.URL, Region: "us-east-1", AccessKey: "test", SecretKey: "test"}, &storage.S3PathBuilder{}, WithProfile(ProviderProfile{Name: "stub", ForcePathStyle: true, Limits: storage.Limits{MaxDeleteBatch: 1}}))
	if err != nil {
		t.Fatal(err)
	}
	err = d.DeleteObjects(t.Context(), "bkt", []string{"a", "b", "c"})
	var bulk *storage.BulkDeleteError
	var batch *storage.DeleteBatchError
	var op *storage.OpError
	if !errors.As(err, &bulk) || !errors.As(err, &batch) || !errors.As(err, &op) || len(bulk.Failures) != 1 || bulk.Failures[0].Key != "a" || !slices.Equal(batch.Unknown, []string{"b"}) || !slices.Equal(batch.Pending, []string{"c"}) {
		t.Fatalf("err=%v batch=%+v", err, batch)
	}
}

func TestPresignOptionsExplicit(t *testing.T) {
	f := storagetest.NewFakeS3()
	defer f.Close()
	d := newStubDriver(t, f)
	ref := storage.MultipartRef{Bucket: stubBucket, Key: "key", UploadID: "id"}
	_, err := d.PresignUploadPartObject(t.Context(), ref, 1, time.Minute, storage.WithContentMD5("ignored"))
	if !errors.Is(err, storage.ErrNotSupported) {
		t.Fatal(err)
	}
	req, err := d.PresignPutObject(t.Context(), stubBucket, "key", time.Minute, storage.WithIfNotExists())
	if err != nil || req.Headers.Get("If-None-Match") != "*" {
		t.Fatalf("conditional header missing: %v %v", req, err)
	}
}
