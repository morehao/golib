package gincontext

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/morehao/golib/gconstant"
	"github.com/morehao/golib/gtrace"
	"github.com/morehao/golib/gutil"
)

func TestSetRequestID(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/", nil)
	for _, id := range []string{"request-one", "request-two"} {
		SetRequestID(c, id)
		ctx := c.Request.Context()
		if GetRequestID(c) != id || gutil.GetRequestID(ctx) != id || gtrace.InjectTraceAndRequestID(ctx, nil).Get(gconstant.HeaderRequestID) != id {
			t.Fatal("inconsistent request ID")
		}
	}
}
