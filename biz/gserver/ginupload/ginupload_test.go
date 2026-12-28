package ginupload

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"github.com/morehao/golib/dbaccess/gormplugin"
	"github.com/morehao/golib/filestore"
	"github.com/morehao/golib/storage"
	_ "github.com/morehao/golib/storage/driver/local"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	testAPIPrefix  = "/v1/ginupload"
	testAppID      = "test-app"
	testSignSecret = "ginupload-test-secret"
	testBucket     = "testbucket"
)

// newTestRouter 构造一个基于真实 local driver 的 HTTP 路由。
func newTestRouter(t *testing.T, appScope bool) (*gin.Engine, *filestore.Store) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("sqlite://:memory:"), &gorm.Config{})
	require.NoError(t, err)
	st, err := storage.New(storage.DriverLocal, storage.Config{
		BaseDir:    t.TempDir(),
		BaseURL:    "http://127.0.0.1:0" + testAPIPrefix + "/objects",
		SignSecret: testSignSecret,
	})
	require.NoError(t, err)
	opts := []filestore.StoreOption{filestore.WithSignSecret(testSignSecret)}
	if appScope {
		opts = append(opts, filestore.WithAppScope())
	}
	fs, err := filestore.New(db, st, testBucket, opts...)
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	if appScope {
		r.Use(func(c *gin.Context) {
			app := c.GetHeader("X-Test-App")
			if app == "" {
				app = testAppID
			}
			c.Request = c.Request.WithContext(gormplugin.WithApp(c.Request.Context(), app))
			c.Next()
		})
	}
	Register(r.Group(testAPIPrefix), fs)
	return r, fs
}

type apiResp struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func decode(t *testing.T, w *httptest.ResponseRecorder) apiResp {
	t.Helper()
	var r apiResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &r))
	return r
}

func doJSON(t *testing.T, router *gin.Engine, method, path, app string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	req, err := http.NewRequest(method, path, &buf)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if app != "" {
		req.Header.Set("X-Test-App", app)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func postForm(t *testing.T, router *gin.Engine, path, app, fileName, content, contentHash string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", fileName)
	require.NoError(t, err)
	_, err = part.Write([]byte(content))
	require.NoError(t, err)
	if contentHash != "" {
		require.NoError(t, mw.WriteField("content_hash", contentHash))
	}
	require.NoError(t, mw.Close())

	req, err := http.NewRequest(http.MethodPost, path, &buf)
	require.NoError(t, err)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if app != "" {
		req.Header.Set("X-Test-App", app)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// --- 同步上传 / 详情 / 删除 ---

func TestHandleUpload_Success(t *testing.T) {
	router, _ := newTestRouter(t, false)
	content := "hello-upload"
	w := postForm(t, router, testAPIPrefix+"/files", "", "test.txt", content, sha256Hex(content))
	r := decode(t, w)
	require.Equal(t, 0, r.Code, r.Msg)
	var fr fileDetailResponse
	require.NoError(t, json.Unmarshal(r.Data, &fr))
	require.NotEmpty(t, fr.FileID)
	require.Equal(t, int64(len(content)), fr.Size)
	require.Equal(t, sha256Hex(content), fr.ContentHash)
	require.Equal(t, "test.txt", fr.Name)
	require.NotContains(t, string(r.Data), "storage_uri", "响应不得暴露共享存储标识")
}

// content_hash 现在是可选预期值：不提供也能上传成功，提供则不匹配会被拒。
func TestHandleUpload_OptionalContentHash(t *testing.T) {
	router, _ := newTestRouter(t, false)
	w := postForm(t, router, testAPIPrefix+"/files", "", "n.txt", "data", "")
	r := decode(t, w)
	require.Equal(t, 0, r.Code, r.Msg)

	w = postForm(t, router, testAPIPrefix+"/files", "", "m.txt", "data", sha256Hex("other"))
	r = decode(t, w)
	require.NotEqual(t, 0, r.Code)
}

func TestHandleGetDetail_Delete(t *testing.T) {
	router, _ := newTestRouter(t, false)
	w := postForm(t, router, testAPIPrefix+"/files", "", "d.txt", "detail", "")
	var fr fileDetailResponse
	require.NoError(t, json.Unmarshal(decode(t, w).Data, &fr))

	w = doJSON(t, router, http.MethodGet, testAPIPrefix+"/files/"+fr.FileID, "", nil)
	require.Equal(t, 0, decode(t, w).Code)

	w = doJSON(t, router, http.MethodDelete, testAPIPrefix+"/files/"+fr.FileID, "", nil)
	require.Equal(t, 0, decode(t, w).Code)

	w = doJSON(t, router, http.MethodGet, testAPIPrefix+"/files/"+fr.FileID, "", nil)
	require.NotEqual(t, 0, decode(t, w).Code)
}

// 两应用隔离：app-b 拿不到 app-a 的 File。
func TestHandle_TwoAppIsolation(t *testing.T) {
	router, _ := newTestRouter(t, true)
	w := postForm(t, router, testAPIPrefix+"/files", "app-a", "secret.txt", "top-secret", "")
	var fr fileDetailResponse
	require.NoError(t, json.Unmarshal(decode(t, w).Data, &fr))
	require.NotEmpty(t, fr.FileID)

	w = doJSON(t, router, http.MethodGet, testAPIPrefix+"/files/"+fr.FileID, "app-b", nil)
	require.NotEqual(t, 0, decode(t, w).Code, "app-b 不得读取 app-a 的文件")

	// app-a 自己可读。
	w = doJSON(t, router, http.MethodGet, testAPIPrefix+"/files/"+fr.FileID, "app-a", nil)
	require.Equal(t, 0, decode(t, w).Code)
}

// 旧入口不可再用。
func TestOldRoutesRemoved(t *testing.T) {
	router, _ := newTestRouter(t, false)
	w := doJSON(t, router, http.MethodPost, testAPIPrefix+"/files/exists-by-hash", "", map[string]string{"content_hash": "x"})
	require.Equal(t, http.StatusNotFound, w.Code)
	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/files/multipart", "", map[string]any{})
	require.Equal(t, http.StatusNotFound, w.Code)
}

// --- 上传任务 HTTP 链路 ---

func TestUploadTask_PresignedE2E(t *testing.T) {
	router, _ := newTestRouter(t, false)
	content := "presigned-http-content"

	w := doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads", "", map[string]any{
		"mode": "presigned", "name": "p.txt", "scene": "s",
	})
	r := decode(t, w)
	require.Equal(t, 0, r.Code, r.Msg)
	var up uploadDetailResponse
	require.NoError(t, json.Unmarshal(r.Data, &up))
	require.NotEmpty(t, up.UploadID)
	require.Equal(t, "uploading", up.Status)

	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads/"+up.UploadID+"/presign-url", "", nil)
	r = decode(t, w)
	require.Equal(t, 0, r.Code, r.Msg)
	var pu presignURLResponse
	require.NoError(t, json.Unmarshal(r.Data, &pu))
	require.NotEmpty(t, pu.URL)

	// 回放预签名 PUT URL。
	u, err := url.Parse(pu.URL)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPut, u.RequestURI(), strings.NewReader(content))
	require.NoError(t, err)
	putW := httptest.NewRecorder()
	router.ServeHTTP(putW, req)
	require.Equal(t, 200, putW.Code, putW.Body.String())

	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads/"+up.UploadID+"/complete", "", map[string]any{})
	r = decode(t, w)
	require.Equal(t, 0, r.Code, r.Msg)
	var fr fileDetailResponse
	require.NoError(t, json.Unmarshal(r.Data, &fr))
	require.Equal(t, sha256Hex(content), fr.ContentHash)

	// 重复完成返回同一 File。
	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads/"+up.UploadID+"/complete", "", map[string]any{})
	require.Equal(t, 0, decode(t, w).Code)
	var fr2 fileDetailResponse
	require.NoError(t, json.Unmarshal(decode(t, w).Data, &fr2))
	require.Equal(t, fr.FileID, fr2.FileID)

	// 下载 /serve 返回上传字节。
	w = doJSON(t, router, http.MethodGet, testAPIPrefix+"/files/"+fr.FileID+"/serve", "", nil)
	require.Equal(t, 200, w.Code)
	require.Equal(t, content, w.Body.String())
}

func TestUploadTask_MultipartE2E(t *testing.T) {
	router, _ := newTestRouter(t, false)
	part1 := "part-one-"
	part2 := "part-two"

	w := doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads", "", map[string]any{
		"mode": "multipart", "name": "big.bin",
	})
	var up uploadDetailResponse
	require.NoError(t, json.Unmarshal(decode(t, w).Data, &up))
	require.NotEmpty(t, up.UploadID)

	var completed []uploadPart
	for i, part := range []string{part1, part2} {
		partNum := i + 1
		w := doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads/"+up.UploadID+"/parts", "", map[string]any{"part_number": partNum})
		r := decode(t, w)
		require.Equal(t, 0, r.Code, r.Msg)
		var pu presignURLResponse
		require.NoError(t, json.Unmarshal(r.Data, &pu))

		u, err := url.Parse(pu.URL)
		require.NoError(t, err)
		req, err := http.NewRequest(http.MethodPut, u.RequestURI(), strings.NewReader(part))
		require.NoError(t, err)
		putW := httptest.NewRecorder()
		router.ServeHTTP(putW, req)
		require.Equal(t, 200, putW.Code, putW.Body.String())
		var pr presignedPartResponse
		require.NoError(t, json.Unmarshal(decode(t, putW).Data, &pr))
		require.Equal(t, partNum, pr.PartNumber)
		require.NotEmpty(t, pr.ETag)
		completed = append(completed, uploadPart{PartNumber: int32(partNum), ETag: pr.ETag})
	}

	// 列出已上传分片。
	w = doJSON(t, router, http.MethodGet, testAPIPrefix+"/uploads/"+up.UploadID+"/parts", "", nil)
	r := decode(t, w)
	require.Equal(t, 0, r.Code, r.Msg)
	var lp listPartsResponse
	require.NoError(t, json.Unmarshal(r.Data, &lp))
	require.Len(t, lp.Parts, 2)

	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads/"+up.UploadID+"/complete", "", map[string]any{"parts": completed})
	r = decode(t, w)
	require.Equal(t, 0, r.Code, r.Msg)
	var fr fileDetailResponse
	require.NoError(t, json.Unmarshal(r.Data, &fr))
	require.Equal(t, sha256Hex(part1+part2), fr.ContentHash)
}

func TestUploadTask_Errors(t *testing.T) {
	router, _ := newTestRouter(t, false)
	w := doJSON(t, router, http.MethodGet, testAPIPrefix+"/uploads/no-such", "", nil)
	require.NotEqual(t, 0, decode(t, w).Code)
	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads/no-such/complete", "", map[string]any{})
	require.NotEqual(t, 0, decode(t, w).Code)

	// 创建任务后取消，再完成应失败。
	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads", "", map[string]any{"mode": "presigned", "name": "x"})
	var up uploadDetailResponse
	require.NoError(t, json.Unmarshal(decode(t, w).Data, &up))
	w = doJSON(t, router, http.MethodDelete, testAPIPrefix+"/uploads/"+up.UploadID, "", nil)
	require.Equal(t, 0, decode(t, w).Code)
	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/uploads/"+up.UploadID+"/complete", "", map[string]any{})
	require.NotEqual(t, 0, decode(t, w).Code)
}

// --- 下载：预签名 GET 往返 ---

func TestPresignedGetURL_RoundTrip(t *testing.T) {
	router, _ := newTestRouter(t, false)
	content := "download me"
	w := postForm(t, router, testAPIPrefix+"/files", "", "d.txt", content, "")
	var fr fileDetailResponse
	require.NoError(t, json.Unmarshal(decode(t, w).Data, &fr))

	w = doJSON(t, router, http.MethodPost, testAPIPrefix+"/files/"+fr.FileID+"/presign-url", "", nil)
	r := decode(t, w)
	require.Equal(t, 0, r.Code, r.Msg)
	var pu presignURLResponse
	require.NoError(t, json.Unmarshal(r.Data, &pu))
	require.Contains(t, pu.URL, "token=")

	u, err := url.Parse(pu.URL)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodGet, u.RequestURI(), nil)
	require.NoError(t, err)
	getW := httptest.NewRecorder()
	router.ServeHTTP(getW, req)
	require.Equal(t, 200, getW.Code)
	body, _ := io.ReadAll(getW.Body)
	require.Equal(t, content, string(body))

	// 去掉 token 必须被拒。
	u2 := *u
	q := u2.Query()
	q.Del("token")
	u2.RawQuery = q.Encode()
	req2, _ := http.NewRequest(http.MethodGet, u2.RequestURI(), nil)
	noTokenW := httptest.NewRecorder()
	router.ServeHTTP(noTokenW, req2)
	require.NotEqual(t, 200, noTokenW.Code)
}
