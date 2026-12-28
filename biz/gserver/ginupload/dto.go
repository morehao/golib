package ginupload

import "net/http"

// --- uri ---

// fileIDURI 绑定文件资源路径参数 :id（gin 原生 ShouldBindUri）
type fileIDURI struct {
	ID string `uri:"id" binding:"required"` // 文件ID
}

// uploadIDURI 绑定上传任务资源路径参数 :uploadID
type uploadIDURI struct {
	UploadID string `uri:"uploadID" binding:"required"` // 上传任务ID
}

// --- common ---

// presignURLResponse 预签名请求的对外契约：客户端必须按 Method + URL + Headers
// 原样发起请求。Headers 是签名覆盖的头，漏发任意一个都会得到 SignatureDoesNotMatch。
type presignURLResponse struct {
	URL       string      `json:"url"`        // 预签名URL
	Method    string      `json:"method"`     // 预签名请求的 HTTP 方法
	Headers   http.Header `json:"headers"`    // 签名覆盖的请求头，必须原样发送
	ExpiresIn int         `json:"expires_in"` // 过期时间(秒)
}

type uploadPart struct {
	PartNumber int32  `json:"part_number" binding:"required,gt=0"` // 分片编号
	ETag       string `json:"etag"`                                // 分片ETag
}

// --- upload ---

// uploadRequest 描述 /files 的 multipart 表单字段契约（仅作文档用途）。
// content_hash 为可选预期值：即使声明命中，服务端也要读取并校验实际内容。
type uploadRequest struct {
	ContentHash string `form:"content_hash"` // 可选预期内容哈希(SHA-256)
}

// createUploadRequest 创建上传任务的请求。
type createUploadRequest struct {
	Mode         string `json:"mode" binding:"required,oneof=multipart presigned"` // 上传模式
	Name         string `json:"name"`                                              // 文件名
	Scene        string `json:"scene"`                                             // 业务场景
	ExpectedHash string `json:"expected_hash"`                                     // 可选预期内容哈希
	ExpectedSize *int64 `json:"expected_size"`                                     // 可选预期大小(字节)
}

// uploadDetailResponse 上传任务对外响应。不暴露共享存储标识（storage_uri 等）。
type uploadDetailResponse struct {
	UploadID     string `json:"upload_id"`               // 上传任务ID
	FileID       string `json:"file_id,omitempty"`       // 结果文件ID(完成后)
	Mode         string `json:"mode"`                    // 上传模式
	Status       string `json:"status"`                  // 任务状态
	Name         string `json:"name"`                    // 文件名
	Scene        string `json:"scene"`                   // 业务场景
	ExpectedHash string `json:"expected_hash,omitempty"` // 预期内容哈希
	ExpectedSize *int64 `json:"expected_size,omitempty"` // 预期字节数
	ExpiresAt    string `json:"expires_at"`              // 上传截止时间(RFC3339)
	CompletedAt  string `json:"completed_at,omitempty"`  // 完成时间(RFC3339)
}

// presignPartRequest 混合绑定：UploadID 来自路径参数 :uploadID，PartNumber 来自 JSON body。
type presignPartRequest struct {
	UploadID   string `uri:"uploadID" json:"-" binding:"required"`                    // 上传任务ID（路径参数）
	PartNumber int32  `json:"part_number" form:"part_number" binding:"required,gt=0"` // 分片编号
}

// completeUploadRequest 混合绑定：UploadID 来自路径参数 :uploadID，Parts 来自 JSON body。
type completeUploadRequest struct {
	UploadID string       `uri:"uploadID" json:"-" binding:"required"` // 上传任务ID（路径参数）
	Parts    []uploadPart `json:"parts"`                               // 分片列表
}

// --- file ---

type fileDetailResponse struct {
	FileID      string `json:"file_id"`      // 文件ID
	ContentHash string `json:"content_hash"` // 内容哈希
	Name        string `json:"name"`         // 文件名
	Scene       string `json:"scene"`        // 业务场景
	Size        int64  `json:"size"`         // 文件大小(字节)
	MimeType    string `json:"mime_type"`    // MIME类型
	CreatedAt   string `json:"created_at"`   // 创建时间(RFC3339)
	UpdatedAt   string `json:"updated_at"`   // 更新时间(RFC3339)
}

// --- presign ---

type presignedPutResponse struct {
	URI string `json:"uri"` // 存储 URI
}

type presignedPartResponse struct {
	PartNumber int    `json:"part_number"` // 分片编号
	ETag       string `json:"etag"`        // 分片 ETag，complete 时回传
}

// listPartsResponse 分片任务已上传分片列表。
type listPartsResponse struct {
	Parts                []presignedPartResponse `json:"parts"`                             // 已上传分片
	IsTruncated          bool                    `json:"is_truncated"`                      // 是否被截断
	NextPartNumberMarker int32                   `json:"next_part_number_marker,omitempty"` // 下一页游标
}

// listPartsQueryRequest 分页参数，均为可选；缺省时由后端返回首页。
type listPartsQueryRequest struct {
	MaxParts         int32 `form:"max_parts" binding:"omitempty,gt=0"`           // 单页最大分片数
	PartNumberMarker int32 `form:"part_number_marker" binding:"omitempty,gte=0"` // 从该分片号之后继续
}
