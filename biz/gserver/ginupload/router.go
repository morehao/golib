package ginupload

import (
	"github.com/gin-gonic/gin"
	"github.com/morehao/golib/filestore"
)

// Register 注册文件服务路由到指定路由组。
// 路由风格规范见 docs/router-style.md §3：RESTful 资源式。
//
// 本函数只把路由挂到传入的 group 上，不注入任何中间件；是否需要（如多业务线 app 注入）
// 由调用方在拿到 group 时自行 group.Use(...) 决定。
func Register(group *gin.RouterGroup, fs *filestore.Store) {
	// files 资源：业务文件（业务只持有 File.ID）
	f := group.Group("/files")
	{
		f.POST("", handleUpload(fs))                     // 上传文件（同步）
		f.GET("/:id", handleGetDetail(fs))               // 文件详情
		f.DELETE("/:id", handleDelete(fs))               // 删除文件（软删除）
		f.POST("/:id/presign-url", handlePresignGet(fs)) // 获取下载预签名 URL
		f.GET("/:id/redirect", handleRedirectByID(fs))   // 302 重定向到文件 URL
		f.GET("/:id/serve", handleServeByID(fs))         // 直接输出文件内容（local）
	}

	// uploads 资源：上传任务（分片上传 / 预签名直传），业务持有 Upload.ID
	u := group.Group("/uploads")
	{
		u.POST("", handleCreateUpload(fs))                      // 创建上传任务
		u.GET("/:uploadID", handleGetUpload(fs))                // 上传任务详情
		u.POST("/:uploadID/presign-url", handlePresignPut(fs))  // 预签名直传地址
		u.POST("/:uploadID/parts", handlePresignUploadPart(fs)) // 获取分片预签名 URL
		u.GET("/:uploadID/parts", handleListParts(fs))          // 列出已上传分片
		u.POST("/:uploadID/complete", handleCompleteUpload(fs)) // 完成上传任务
		u.DELETE("/:uploadID", handleAbortUpload(fs))           // 取消上传任务
	}

	if fs.IsLocal() {
		// objects 资源（本地存储的预签名直传/直读；必须校验 token，禁止任意 Key 绕过）
		o := group.Group("/objects")
		{
			o.PUT("/:bucket/*key", handlePresignedPut(fs))
			o.GET("/:bucket/*key", handlePresignedGet(fs))
		}
	}
}
