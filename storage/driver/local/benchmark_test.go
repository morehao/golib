package local

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/morehao/golib/storage"
)

func BenchmarkListPage(b *testing.B) {
	d := testDisk(b)
	for i := range 1000 {
		putText(b, d, "bkt", fmt.Sprintf("%02d/%04d", i/100, i), "data")
	}
	b.ReportAllocs()
	for b.Loop() {
		page, err := d.ListObjects(b.Context(), "bkt", "09/", storage.WithStartAfter("09/0949"), storage.WithMaxKeys(25))
		if err != nil || len(page.Contents) != 25 {
			b.Fatal(err)
		}
	}
}

func BenchmarkParallelParts(b *testing.B) {
	d := testDisk(b)
	ctx := b.Context()
	id, err := d.CreateMultipart(ctx, "bkt", "x", storage.CreateMultipartInput{})
	if err != nil {
		b.Fatal(err)
	}
	ref := storage.MultipartRef{Bucket: "bkt", Key: "x", UploadID: id}
	data := strings.Repeat("x", 256<<10)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	var worker atomic.Int32
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		n := worker.Add(1)
		for pb.Next() {
			if _, err := d.UploadPart(ctx, ref, n, strings.NewReader(data)); err != nil {
				b.Error(err)
				return
			}
		}
	})
}

func BenchmarkCompleteMultipart(b *testing.B) {
	d := testDisk(b)
	data := strings.Repeat("a", 1<<20)
	b.SetBytes(int64(len(data) * 8))
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		id, err := d.CreateMultipart(b.Context(), "bkt", "merged", storage.CreateMultipartInput{})
		if err != nil {
			b.Fatal(err)
		}
		ref := storage.MultipartRef{Bucket: "bkt", Key: "merged", UploadID: id}
		var parts []storage.PartInfo
		for i := 1; i <= 8; i++ {
			part, err := d.UploadPart(b.Context(), ref, int32(i), strings.NewReader(data))
			if err != nil {
				b.Fatal(err)
			}
			parts = append(parts, *part)
		}
		b.StartTimer()
		info, err := d.CompleteMultipart(b.Context(), ref, parts)
		if err != nil || info.Size != 8<<20 {
			b.Fatal(err)
		}
	}
}
