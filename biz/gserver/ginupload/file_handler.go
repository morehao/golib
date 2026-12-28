package ginupload

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/filestore"
)

// @Tags 文件
// @Summary 获取文件详情
// @accept application/json
// @Produce application/json
// @Param id path string true "文件ID"
// @Success 200 {object} gincontext.DtoRender{data=fileDetailResponse}
// @Router /files/{id} [get]
func handleGetDetail(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uri fileIDURI
		if err := c.ShouldBindUri(&uri); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}

		detail, err := fs.Get(c.Request.Context(), uri.ID)
		if err != nil {
			gincontext.Fail(c, err)
			return
		}

		gincontext.Success(c, toFileResp(detail))
	}
}

// @Tags 文件
// @Summary 获取文件下载地址
// @accept application/json
// @Produce application/json
// @Param id path string true "文件ID"
// @Success 200 {object} gincontext.DtoRender{data=presignURLResponse}
// @Router /files/{id}/presign-url [post]
func handlePresignGet(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uri fileIDURI
		if err := c.ShouldBindUri(&uri); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}

		presigned, err := fs.PresignGet(c.Request.Context(), uri.ID)
		if err != nil {
			gincontext.Fail(c, err)
			return
		}

		gincontext.Success(c, presignURLResponse{
			URL:       presigned.URL,
			Method:    presigned.Method,
			Headers:   presigned.Headers,
			ExpiresIn: int(fs.GetExpiry().Seconds()),
		})
	}
}

// @Tags 文件
// @Summary 删除文件
// @accept application/json
// @Produce application/json
// @Param id path string true "文件ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /files/{id} [delete]
func handleDelete(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uri fileIDURI
		if err := c.ShouldBindUri(&uri); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}

		if err := fs.Delete(c.Request.Context(), uri.ID); err != nil {
			// DELETE 语义幂等：记录不存在时按成功处理
			if errors.Is(err, filestore.ErrFileNotFound) {
				gincontext.Success(c, nil)
				return
			}
			gincontext.Fail(c, err)
			return
		}

		gincontext.Success(c, nil)
	}
}

// @Tags 文件
// @Summary 重定向获取文件URL
// @Produce application/json
// @Param id path string true "文件ID"
// @Success 302 {string} string "重定向到文件URL"
// @Router /files/{id}/redirect [get]
func handleRedirectByID(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uri fileIDURI
		if err := c.ShouldBindUri(&uri); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		redirectToFileURL(c, fs, uri.ID)
	}
}

func redirectToFileURL(c *gin.Context, fs *filestore.Store, fileID string) {
	presigned, err := fs.PresignGet(c.Request.Context(), fileID)
	if err != nil {
		gincontext.Fail(c, err)
		return
	}
	c.Redirect(http.StatusFound, presigned.URL)
}

// @Tags 文件
// @Summary 直接获取文件内容（仅 local storage 有效）
// @Produce application/octet-stream
// @Param id path string true "文件ID"
// @Success 200 {file} file "文件内容"
// @Router /files/{id}/serve [get]
func handleServeByID(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uri fileIDURI
		if err := c.ShouldBindUri(&uri); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		serveFileByID(c, fs, uri.ID)
	}
}

// serveFileByID 按文件ID输出文件内容
func serveFileByID(c *gin.Context, fs *filestore.Store, fileID string) {
	rc, detail, err := fs.Open(c.Request.Context(), fileID)
	if err != nil {
		gincontext.Fail(c, err)
		return
	}
	defer rc.Close()

	if detail.MimeType != "" {
		c.Header("Content-Type", detail.MimeType)
	} else {
		c.Header("Content-Type", "application/octet-stream")
	}
	c.Header("Content-Disposition", fmt.Sprintf("inline; filename=\"%s\"", detail.Name))
	if detail.Size > 0 {
		c.Header("Content-Length", strconv.FormatInt(detail.Size, 10))
	}
	c.Status(http.StatusOK)

	if _, err := io.Copy(c.Writer, rc); err != nil {
		_ = c.Error(err)
	}
}

func toFileResp(detail *filestore.File) *fileDetailResponse {
	return &fileDetailResponse{
		FileID:      detail.ID,
		ContentHash: detail.ContentHash,
		Name:        detail.Name,
		Scene:       detail.Scene,
		Size:        detail.Size,
		MimeType:    detail.MimeType,
		CreatedAt:   detail.CreatedAt.Format(time.RFC3339),
		UpdatedAt:   detail.UpdatedAt.Format(time.RFC3339),
	}
}
