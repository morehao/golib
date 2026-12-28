package s3base

import (
	"io"
)

// ---------- 字节计数 ----------

// countingReader 统计单次顺序读取的字节数。
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// countingReadSeeker 统计"到达过的最大绝对偏移"，作为对象大小。
// 用最大偏移而不是累加，是为了在 SDK 重试回绕 body 后重复读取时不重复计数。
type countingReadSeeker struct {
	rs  io.ReadSeeker
	pos int64
	max int64
}

func (c *countingReadSeeker) Read(p []byte) (int, error) {
	n, err := c.rs.Read(p)
	c.pos += int64(n)
	if c.pos > c.max {
		c.max = c.pos
	}
	return n, err
}

func (c *countingReadSeeker) Seek(offset int64, whence int) (int64, error) {
	pos, err := c.rs.Seek(offset, whence)
	if err != nil {
		return pos, err
	}
	c.pos = pos
	return pos, nil
}

// newCountingBody 包装上传 body，返回实际写入字节数的读取函数。
//
// 为什么必须自己计数：PutObjectOutput.Size 只在向 S3 Express One Zone 目录桶
// 追加（append）的场景返回，普通 PutObject 恒为 nil，aws.ToInt64 得到 0，
// 直接采信就会把对象大小落库为 0。
//
// 若 body 本身可 Seek（例如 *os.File、*bytes.Reader），包装后继续暴露 Seek，
// 保证 SDK 在重试时仍能回绕 body 重新发送。
func newCountingBody(body io.Reader) (io.Reader, func() int64) {
	if rs, ok := body.(io.ReadSeeker); ok {
		c := &countingReadSeeker{rs: rs}
		return c, func() int64 { return c.max }
	}
	c := &countingReader{r: body}
	return c, func() int64 { return c.n }
}
