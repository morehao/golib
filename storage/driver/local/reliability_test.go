package local

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/morehao/golib/storage"
)

func testDisk(t testing.TB) *driver {
	t.Helper()
	s, err := New(storage.Config{BaseDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return s.(*driver)
}

func putText(t testing.TB, d *driver, b, k, v string) {
	t.Helper()
	if _, err := d.PutObject(t.Context(), b, k, strings.NewReader(v)); err != nil {
		t.Fatal(err)
	}
}

func expectText(t testing.TB, d *driver, b, k, v string) {
	t.Helper()
	data, err := os.ReadFile(d.dataPath(b, k))
	if err != nil || string(data) != v {
		t.Fatalf("%s got %q, %v", k, data, err)
	}
}

func TestDiskReplacement(t *testing.T) {
	d := testDisk(t)
	putText(t, d, "bkt", "x.tmp", "keep")
	putText(t, d, "bkt", "x", "original")
	expectText(t, d, "bkt", "x.tmp", "keep")
}

func TestDiskCopyIsolation(t *testing.T) {
	d := testDisk(t)
	putText(t, d, "bkt", "x", "original")
	if err := d.CopyObject(t.Context(), "bkt", "x", "bkt", "y"); err != nil {
		t.Fatal(err)
	}
	putText(t, d, "src", "z", "other")
	if err := d.CopyObject(t.Context(), "src", "z", "bkt", "y"); err != nil {
		t.Fatal(err)
	}
	expectText(t, d, "bkt", "x", "original")
	expectText(t, d, "bkt", "y", "other")
	if err := d.CopyObject(t.Context(), "src", "missing", "bkt", "y"); err == nil {
		t.Fatal("expected failure")
	}
	expectText(t, d, "bkt", "y", "other")
}

func TestDiskPartRetry(t *testing.T) {
	d := testDisk(t)
	ctx := t.Context()
	id, err := d.CreateMultipart(ctx, "bkt", "x", storage.CreateMultipartInput{})
	if err != nil {
		t.Fatal(err)
	}
	ref := storage.MultipartRef{Bucket: "bkt", Key: "x", UploadID: id}
	p, err := d.UploadPart(ctx, ref, 1, strings.NewReader("old"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.UploadPart(ctx, ref, 1, iotest.ErrReader(io.ErrUnexpectedEOF)); err == nil {
		t.Fatal("expected failure")
	}
	if _, err = d.CompleteMultipart(ctx, ref, []storage.PartInfo{*p}); err != nil {
		t.Fatal(err)
	}
	expectText(t, d, "bkt", "x", "old")
}

func TestDiskPageOrder(t *testing.T) {
	d := testDisk(t)
	for _, k := range []string{"a/b", "a.txt", "a-b", "a/c", "a0"} {
		putText(t, d, "bkt", k, k)
	}
	for _, recursive := range []bool{false, true} {
		var got []string
		token := ""
		for range 7 {
			page, err := d.ListObjects(t.Context(), "bkt", "", storage.WithRecursive(recursive), storage.WithMaxKeys(1), storage.WithContinuationToken(token))
			if err != nil {
				t.Fatal(err)
			}
			for _, o := range page.Contents {
				got = append(got, o.Key)
			}
			got = append(got, page.CommonPrefixes...)
			if !page.IsTruncated {
				break
			}
			token = page.NextContinuationToken
		}
		want := "a-b,a.txt,a/,a0"
		if recursive {
			want = "a-b,a.txt,a/b,a/c,a0"
		}
		if strings.Join(got, ",") != want {
			t.Errorf("got %v want %s", got, want)
		}
	}
}

func TestDiskAttributesAndRollback(t *testing.T) {
	d := testDisk(t)
	ctx := t.Context()
	put := func(v string) error {
		_, err := d.PutObject(ctx, "bkt", "x", strings.NewReader(v), storage.WithMetadata(map[string]string{"v": v}), storage.WithContentType("text/plain"))
		return err
	}
	if err := put("old"); err != nil {
		t.Fatal(err)
	}
	p := metaPath(d.baseDir, "bkt", "x")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	if err := put("new"); err == nil {
		t.Fatal("expected metadata write failure")
	}
	expectText(t, d, "bkt", "x", "old")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	for _, corrupt := range []bool{false, true} {
		if corrupt {
			if err := os.WriteFile(p, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		info, err := d.HeadObject(ctx, "bkt", "x")
		if err != nil || info.Metadata["v"] != "old" || info.ContentType != "text/plain" {
			t.Fatalf("recovery: %+v %v", info, err)
		}
	}
}

func TestDiskAliasesAndOptions(t *testing.T) {
	d := testDisk(t)
	for _, key := range []string{".", "a/./b", "a/b/", "a/../b", "a\\b"} {
		if _, err := d.HeadObject(t.Context(), "bkt", key); !errors.Is(err, storage.ErrInvalidPath) {
			t.Errorf("%s: %v", key, err)
		}
	}
	putText(t, d, "bkt", "ok..txt", "ok")
	_, err := d.PresignUploadPartObject(t.Context(), storage.MultipartRef{Bucket: "bkt", Key: "k", UploadID: "u"}, 1, time.Minute, storage.WithContentMD5("ignored"))
	if !errors.Is(err, storage.ErrNotSupported) {
		t.Fatal(err)
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestDiskCancel(t *testing.T) {
	d := testDisk(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	putText(t, d, "bkt", "x", "old")
	_, err := d.PutObject(ctx, "bkt", "x", readFunc(func(p []byte) (int, error) { cancel(); return copy(p, "new"), io.EOF }))
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	expectText(t, d, "bkt", "x", "old")
	entries, err := os.ReadDir(d.baseDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".stage-") {
			t.Fatal(e.Name())
		}
	}
	if _, err := d.ListObjects(ctx, "bkt", ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDiskInFlightPart(t *testing.T) {
	for _, action := range []string{"commit", "abort", "complete"} {
		t.Run(action, func(t *testing.T) {
			d := testDisk(t)
			ctx := t.Context()
			id, err := d.CreateMultipart(ctx, "bkt", "x", storage.CreateMultipartInput{})
			if err != nil {
				t.Fatal(err)
			}
			ref := storage.MultipartRef{Bucket: "bkt", Key: "x", UploadID: id}
			started := make(chan struct{})
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			done := make(chan error, 1)
			go func() {
				_, err := d.UploadPart(ctx, ref, 2, readFunc(func(p []byte) (int, error) { close(started); <-release; return copy(p, "second"), io.EOF }))
				done <- err
			}()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("upload did not start")
			}
			timer := time.AfterFunc(5*time.Second, unblock)
			defer timer.Stop()
			part, err := d.UploadPart(ctx, ref, 1, strings.NewReader("first"))
			if err != nil {
				t.Fatal(err)
			}
			list, err := d.ListParts(ctx, ref)
			if err != nil || len(list.Parts) != 1 {
				t.Fatalf("in flight: %+v %v", list, err)
			}
			switch action {
			case "abort":
				err = d.AbortMultipart(ctx, ref)
			case "complete":
				_, err = d.CompleteMultipart(ctx, ref, []storage.PartInfo{*part})
			}
			if err != nil {
				t.Fatal(err)
			}
			unblock()
			err = <-done
			if action == "commit" {
				if err != nil {
					t.Fatal(err)
				}
				list, err = d.ListParts(ctx, ref)
				if err != nil || len(list.Parts) != 2 {
					t.Fatalf("%+v %v", list, err)
				}
			} else if !errors.Is(err, storage.ErrMultipartAborted) {
				t.Fatalf("late commit: %v", err)
			}
			if action == "complete" {
				expectText(t, d, "bkt", "x", "first")
			}
		})
	}
}

func TestCopyPublicationFailureKeepsDestination(t *testing.T) {
	d := testDisk(t)
	putText(t, d, "bkt", "src", "new")
	putText(t, d, "bkt", "dst", "old")
	p := metaPath(d.baseDir, "bkt", "dst")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	if err := d.CopyObject(t.Context(), "bkt", "src", "bkt", "dst"); err == nil {
		t.Fatal("expected publication failure")
	}
	expectText(t, d, "bkt", "dst", "old")
}

func TestLegacyPartCanResume(t *testing.T) {
	d := testDisk(t)
	id, err := d.mp.Create("bkt", "x", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	um := d.mp.UploadMeta(id)
	um.Parts[1] = "149603e6c03516362a8da23f624db945"
	if err := d.mp.saveSession(id, um); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.mp.uploadDir(id), partFileName(1)), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	d.mp = newMultipartStore(d.baseDir, 0)
	ref := storage.MultipartRef{Bucket: "bkt", Key: "x", UploadID: id}
	if _, err := d.UploadPart(t.Context(), ref, 2, strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	l, err := d.ListParts(t.Context(), ref)
	if err != nil || len(l.Parts) != 2 {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := d.CompleteMultipart(t.Context(), ref, l.Parts); err != nil {
		t.Fatal(err)
	}
	expectText(t, d, "bkt", "x", "oldnew")
}
