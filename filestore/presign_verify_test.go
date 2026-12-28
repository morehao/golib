package filestore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/morehao/golib/storage"
	"github.com/stretchr/testify/require"
)

const tokenTestSecret = "presign-test-secret"

func buildToken(t *testing.T, secret, bucket, key string, payload map[string]any) (string, string) {
	t.Helper()
	payload["key"] = bucket + "/" + key
	if _, ok := payload["exp"]; !ok {
		payload["exp"] = time.Now().UTC().Add(time.Hour).Unix()
	}
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	b64 := base64.URLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(b64))
	return b64 + "." + base64.URLEncoding.EncodeToString(mac.Sum(nil)),
		jsonNumber(payload["exp"])
}

func jsonNumber(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// TestParsePresignedToken_PartPayload 分片 token 必须解析出 upload_id 与 part_number。
func TestParsePresignedToken_PartPayload(t *testing.T) {
	token, expires := buildToken(t, tokenTestSecret, "bkt", "k/obj.bin", map[string]any{
		"op": storage.PresignOpPutPart, "upload_id": "upload-123", "part_number": 7,
	})

	payload, err := ParsePresignedToken(tokenTestSecret, "bkt", "k/obj.bin", token, expires)
	require.NoError(t, err)
	require.Equal(t, storage.PresignOpPutPart, payload.Op)
	require.Equal(t, "upload-123", payload.UploadID)
	require.Equal(t, 7, payload.PartNumber)

	// op 匹配校验由调用方负责：VerifyPresignedToken 仍要求 op 一致
	_, err = VerifyPresignedToken(tokenTestSecret, "bkt", "k/obj.bin", storage.PresignOpPutPart, token, expires)
	require.NoError(t, err)
	_, err = VerifyPresignedToken(tokenTestSecret, "bkt", "k/obj.bin", storage.PresignOpPut, token, expires)
	require.ErrorIs(t, err, storage.ErrPresignOpMismatch)
}

// TestParsePresignedToken_RejectsBrokenPartToken 结构不完整的分片 token 必须被拒绝，
// 否则消费端会拿空 upload_id 去写分片。
func TestParsePresignedToken_RejectsBrokenPartToken(t *testing.T) {
	cases := map[string]map[string]any{
		"missing upload_id": {"op": storage.PresignOpPutPart, "part_number": 1},
		"missing part":      {"op": storage.PresignOpPutPart, "upload_id": "u1"},
		"zero part":         {"op": storage.PresignOpPutPart, "upload_id": "u1", "part_number": 0},
		"unknown op":        {"op": "delete_everything"},
	}
	for name, fields := range cases {
		token, expires := buildToken(t, tokenTestSecret, "bkt", "obj.bin", fields)
		_, err := ParsePresignedToken(tokenTestSecret, "bkt", "obj.bin", token, expires)
		require.ErrorIs(t, err, storage.ErrPresignInvalidToken, name)
	}
}

// TestParsePresignedToken_Checks 签名/有效期/key/expires 参数任一不符都必须拒绝。
func TestParsePresignedToken_Checks(t *testing.T) {
	future := time.Now().UTC().Add(time.Hour).Unix()
	token, _ := buildToken(t, tokenTestSecret, "bkt", "obj.bin", map[string]any{"op": storage.PresignOpGet, "exp": future})
	expires := jsonNumber(future)

	_, err := ParsePresignedToken("wrong-secret", "bkt", "obj.bin", token, expires)
	require.ErrorIs(t, err, storage.ErrPresignInvalidToken, "签名不符")

	_, err = ParsePresignedToken(tokenTestSecret, "bkt", "other.bin", token, expires)
	require.ErrorIs(t, err, storage.ErrPresignKeyMismatch, "key 不符")

	_, err = ParsePresignedToken(tokenTestSecret, "bkt", "obj.bin", token, "9999999999")
	require.ErrorIs(t, err, storage.ErrPresignInvalidToken, "expires 参数与载荷不符")

	past := time.Now().UTC().Add(-time.Hour).Unix()
	expired, _ := buildToken(t, tokenTestSecret, "bkt", "obj.bin", map[string]any{"op": storage.PresignOpGet, "exp": past})
	_, err = ParsePresignedToken(tokenTestSecret, "bkt", "obj.bin", expired, jsonNumber(past))
	require.ErrorIs(t, err, storage.ErrPresignExpired)

	_, err = ParsePresignedToken("", "bkt", "obj.bin", token, expires)
	require.Error(t, err, "未配置签名密钥时必须拒绝")
}

// uploadPartRecorder 记录 UploadPart 收到的参数与内容。
type uploadPartRecorder struct {
	storage.Storage
	lastUploadID   string
	lastPartNumber int32
	lastPartBody   string
}

func (r *uploadPartRecorder) UploadPart(_ context.Context, ref storage.MultipartRef, number int32, body io.Reader) (*storage.PartInfo, error) {
	r.lastUploadID = ref.UploadID
	r.lastPartNumber = number
	if body != nil {
		b, err := io.ReadAll(body)
		if err != nil {
			return nil, err
		}
		r.lastPartBody = string(b)
	}
	return &storage.PartInfo{PartNumber: number, ETag: "mock-part-etag"}, nil
}

// TestHandlePresignedUploadPart 分片请求体应原样流式写入对应分片会话。
func TestHandlePresignedUploadPart(t *testing.T) {
	db := newTestDB(t)
	st := &uploadPartRecorder{}
	fs, err := New(db, st, "test-bucket")
	require.NoError(t, err)

	part, err := fs.HandlePresignedUploadPart(context.Background(), "test-bucket", "k.bin", "upload-1", 3, strings.NewReader("part-body"))
	require.NoError(t, err)
	require.Equal(t, int32(3), part.PartNumber)
	require.Equal(t, "upload-1", st.lastUploadID)
	require.Equal(t, int32(3), st.lastPartNumber)
	require.Equal(t, "part-body", st.lastPartBody)
}
