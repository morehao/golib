package ginupload

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/filestore"
)

// failFileOp 把需要以非 200 状态码表达的业务错误映射为 HTTP 409（资源冲突），
// 其余错误沿用本包统一的 JSON envelope（HTTP 200 + code != 0，见 gincontext.Fail）。
//
// 409 的业务含义：
//   - filestore.ErrUploadInProgress：上传任务正被其他请求处理（并发 complete 输家）；
//   - filestore.ErrSizeMismatch：预期/实测大小不一致；
//   - filestore.ErrHashMismatch：预期哈希与实测内容不一致；
//   - filestore.ErrUploadExpired / ErrUploadNotActive / ErrUploadModeMismatch：任务状态或模式冲突。
func failFileOp(c *gin.Context, err error) {
	switch {
	case errors.Is(err, filestore.ErrUploadInProgress),
		errors.Is(err, filestore.ErrSizeMismatch),
		errors.Is(err, filestore.ErrHashMismatch),
		errors.Is(err, filestore.ErrUploadExpired),
		errors.Is(err, filestore.ErrUploadNotActive),
		errors.Is(err, filestore.ErrUploadModeMismatch):
		gincontext.FailWithStatus(c, http.StatusConflict, err)
		return
	}
	gincontext.Fail(c, err)
}
