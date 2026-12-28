package ginupload

import (
	"os"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestUploadRequest_DocsMatchBinding 锁定「swagger 文档字段与绑定 tag 一致」。
// content_hash 已改为可选预期值：请求不带它也能上传。
func TestUploadRequest_DocsMatchBinding(t *testing.T) {
	field, ok := reflect.TypeOf(uploadRequest{}).FieldByName("ContentHash")
	require.True(t, ok, "uploadRequest 必须保留 ContentHash 字段作为文档契约")
	require.Equal(t, "content_hash", field.Tag.Get("form"), "表单字段名由 form tag 决定")
	require.NotContains(t, field.Tag.Get("binding"), "required", "content_hash 为可选预期值，不再是必填")

	source, err := os.ReadFile("upload_handler.go")
	require.NoError(t, err)
	require.Contains(t, string(source), "@Param req formData uploadRequest true",
		"注解必须引用文档 DTO，swaggo 据此把 binding 写入 docs")
	require.NotContains(t, string(source), "@Param content_hash formData",
		"禁止在注解里手写 content_hash，避免出现第二个来源")
}
