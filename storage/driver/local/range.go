package local

import (
	"bytes"
	"io"
)

// rangeReader 从底层 Reader 中截取 [start, end] 闭区间的字节。
type rangeReader struct {
	rc    io.ReadCloser // 底层 Reader
	pos   int64         // 当前读取位置
	end   int64         // 结束字节偏移（包含）
	start int64         // 起始字节偏移（包含）
}

func newRangeReader(rc io.ReadCloser, start, end, totalSize int64) io.ReadCloser {
	if start < 0 {
		start = 0
	}
	if end >= totalSize {
		end = totalSize - 1
	}
	// 越界/空区间：必须关闭底层 reader，否则每次越界 Range 请求都会泄漏一个 fd。
	if start > end || totalSize <= 0 || start >= totalSize {
		_ = rc.Close()
		return io.NopCloser(bytes.NewReader(nil))
	}
	if s, ok := rc.(io.Seeker); ok {
		if _, err := s.Seek(start, io.SeekStart); err != nil {
			_ = rc.Close()
			return io.NopCloser(bytes.NewReader(nil))
		}
	} else if _, err := io.CopyN(io.Discard, rc, start); err != nil {
		// 不可 seek 的底层 reader：丢弃前 start 字节
		_ = rc.Close()
		return io.NopCloser(bytes.NewReader(nil))
	}
	return &rangeReader{rc: rc, pos: start, end: end, start: start}
}

func (r *rangeReader) Read(p []byte) (int, error) {
	if r.pos > r.end {
		return 0, io.EOF
	}
	maxRead := r.end - r.pos + 1
	if int64(len(p)) > maxRead {
		p = p[:maxRead]
	}
	n, err := r.rc.Read(p)
	r.pos += int64(n)
	return n, err
}

func (r *rangeReader) Close() error { return r.rc.Close() }
