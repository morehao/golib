package ginupload

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/morehao/golib/biz/gcontext/gincontext"
	"github.com/morehao/golib/filestore"
	"github.com/morehao/golib/storage"
)

// maxFormFieldBytes 单个非文件表单字段的最大字节数。
const maxFormFieldBytes = 1 << 20 // 1MB

// @Tags 文件
// @Summary 上传文件
// @accept multipart/form-data
// @Produce application/json
// @Param file formData file true "上传文件"
// @Param req formData uploadRequest true "表单字段"
// @Success 200 {object} gincontext.DtoRender{data=fileDetailResponse}
// @Router /files [post]
//
// 上传说明：对象 key 由服务端生成，客户端无法指定落点。文件内容经服务端代理写入
// 存储，并由服务端边写边计数得到权威 size / SHA-256 / MIME。
// content_hash 与 size 只是可选的预期值，不匹配会被拒绝。
func handleUpload(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		if limit := fs.MaxUploadBytes(); limit > 0 {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		if err := c.Request.ParseMultipartForm(maxFormFieldBytes); err != nil {
			failUpload(c, err)
			return
		}
		defer func() { _ = c.Request.MultipartForm.RemoveAll() }()

		contentHash := strings.TrimSpace(c.Query("content_hash"))
		if v := strings.TrimSpace(c.Request.FormValue("content_hash")); v != "" {
			contentHash = v
		}

		fh, err := c.FormFile("file")
		if err != nil {
			gincontext.Fail(c, fmt.Errorf("file is required: %w", err))
			return
		}
		f, err := fh.Open()
		if err != nil {
			gincontext.Fail(c, fmt.Errorf("open file: %w", err))
			return
		}
		defer f.Close()

		detail, err := fs.Upload(c.Request.Context(), filestore.UploadRequest{
			ContentHash: contentHash,
			Name:        fh.Filename,
			Size:        fh.Size,
			MimeType:    fh.Header.Get("Content-Type"),
			Reader:      f,
		})
		if err != nil {
			failFileOp(c, fmt.Errorf("upload: %w", err))
			return
		}
		gincontext.Success(c, toFileResp(detail))
	}
}

// failUpload 区分「请求体超限」与其他读取错误，给出可定位的报错。
func failUpload(c *gin.Context, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		gincontext.Fail(c, fmt.Errorf("upload exceeds max size %d bytes", maxErr.Limit))
		return
	}
	gincontext.Fail(c, fmt.Errorf("upload failed: %w", err))
}

// @Tags 上传任务
// @Summary 创建上传任务
// @accept application/json
// @Produce application/json
// @Param req body createUploadRequest true "创建上传任务"
// @Success 200 {object} gincontext.DtoRender{data=uploadDetailResponse}
// @Router /uploads [post]
func handleCreateUpload(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req createUploadRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		up, err := fs.CreateUpload(c.Request.Context(), filestore.CreateUploadRequest{
			Mode:         filestore.UploadMode(req.Mode),
			Name:         req.Name,
			Scene:        req.Scene,
			ExpectedHash: req.ExpectedHash,
			ExpectedSize: req.ExpectedSize,
		})
		if err != nil {
			failFileOp(c, err)
			return
		}
		gincontext.Success(c, toUploadResp(up))
	}
}

// @Tags 上传任务
// @Summary 获取上传任务详情
// @accept application/json
// @Produce application/json
// @Param uploadID path string true "上传任务ID"
// @Success 200 {object} gincontext.DtoRender{data=uploadDetailResponse}
// @Router /uploads/{uploadID} [get]
func handleGetUpload(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uri uploadIDURI
		if err := c.ShouldBindUri(&uri); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		up, err := fs.GetUpload(c.Request.Context(), uri.UploadID)
		if err != nil {
			gincontext.Fail(c, err)
			return
		}
		gincontext.Success(c, toUploadResp(up))
	}
}

// @Tags 上传任务
// @Summary 获取上传分片地址
// @accept application/json
// @Produce application/json
// @Param uploadID path string true "上传任务ID"
// @Param req body presignPartRequest true "分片上传"
// @Success 200 {object} gincontext.DtoRender{data=presignURLResponse}
// @Router /uploads/{uploadID}/parts [post]
func handlePresignUploadPart(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req presignPartRequest
		if err := gincontext.BindPathParams(c, &req); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		presigned, err := fs.PresignUploadPart(c.Request.Context(), req.UploadID, req.PartNumber)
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

// @Tags 上传任务
// @Summary 列出已上传分片
// @accept application/json
// @Produce application/json
// @Param uploadID path string true "上传任务ID"
// @Param max_parts query int false "单页最大分片数"
// @Param part_number_marker query int false "从该分片号之后继续列举"
// @Success 200 {object} gincontext.DtoRender{data=listPartsResponse}
// @Router /uploads/{uploadID}/parts [get]
func handleListParts(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uri uploadIDURI
		if err := c.ShouldBindUri(&uri); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		var query listPartsQueryRequest
		if err := c.ShouldBindQuery(&query); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		var opts []storage.ListPartsOption
		if query.MaxParts > 0 {
			opts = append(opts, storage.WithMaxParts(query.MaxParts))
		}
		if query.PartNumberMarker > 0 {
			opts = append(opts, storage.WithPartNumberMarker(query.PartNumberMarker))
		}
		out, err := fs.ListParts(c.Request.Context(), uri.UploadID, opts...)
		if err != nil {
			gincontext.Fail(c, err)
			return
		}
		parts := make([]presignedPartResponse, len(out.Parts))
		for i, p := range out.Parts {
			parts[i] = presignedPartResponse{PartNumber: int(p.PartNumber), ETag: p.ETag}
		}
		gincontext.Success(c, listPartsResponse{
			Parts:                parts,
			IsTruncated:          out.IsTruncated,
			NextPartNumberMarker: out.NextPartNumberMarker,
		})
	}
}

// @Tags 上传任务
// @Summary 完成上传任务
// @accept application/json
// @Produce application/json
// @Param uploadID path string true "上传任务ID"
// @Param req body completeUploadRequest true "完成上传"
// @Success 200 {object} gincontext.DtoRender{data=fileDetailResponse}
// @Router /uploads/{uploadID}/complete [post]
func handleCompleteUpload(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req completeUploadRequest
		if err := gincontext.BindPathParams(c, &req); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		parts := make([]storage.PartInfo, len(req.Parts))
		for i, p := range req.Parts {
			parts[i] = storage.PartInfo{PartNumber: p.PartNumber, ETag: p.ETag}
		}
		detail, err := fs.CompleteUpload(c.Request.Context(), filestore.CompleteUploadRequest{
			ID:    req.UploadID,
			Parts: parts,
		})
		if err != nil {
			failFileOp(c, err)
			return
		}
		gincontext.Success(c, toFileResp(detail))
	}
}

// @Tags 上传任务
// @Summary 取消上传任务
// @accept application/json
// @Produce application/json
// @Param uploadID path string true "上传任务ID"
// @Success 200 {object} gincontext.DtoRender
// @Router /uploads/{uploadID} [delete]
func handleAbortUpload(fs *filestore.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uri uploadIDURI
		if err := c.ShouldBindUri(&uri); err != nil {
			gincontext.Fail(c, fmt.Errorf("invalid request: %w", err))
			return
		}
		if err := fs.AbortUpload(c.Request.Context(), uri.UploadID); err != nil {
			gincontext.Fail(c, err)
			return
		}
		gincontext.Success(c, nil)
	}
}

func toUploadResp(u *filestore.UploadTask) uploadDetailResponse {
	resp := uploadDetailResponse{
		UploadID:     u.ID,
		FileID:       u.FileID,
		Mode:         string(u.Mode),
		Status:       string(u.Status),
		Name:         u.Name,
		Scene:        u.Scene,
		ExpectedHash: u.ExpectedHash,
		ExpectedSize: u.ExpectedSize,
		ExpiresAt:    u.ExpiresAt.Format(time.RFC3339),
	}
	if u.CompletedAt != nil {
		resp.CompletedAt = u.CompletedAt.Format(time.RFC3339)
	}
	return resp
}
