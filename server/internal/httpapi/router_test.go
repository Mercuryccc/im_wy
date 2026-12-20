package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	NewRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Status != "ok" || body.Version == "" {
		t.Errorf("body = %+v, want status ok and a version", body)
	}
}

func TestUnknownRouteReturnsErrorBody(t *testing.T) {
	rec := httptest.NewRecorder()
	NewRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/nope", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	var body protocol.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Err.Code != protocol.CodeNotFound || body.Err.Msg == "" {
		t.Errorf("err = %+v, want code %q and a message", body.Err, protocol.CodeNotFound)
	}
}

// 不信任任何代理：ClientIP 取连接的对端地址，忽略客户端自己带的 X-Forwarded-For（登录的允许网段据此判断）。
func TestClientIPIgnoresForwardedFor(t *testing.T) {
	var got string
	r := NewRouter(func(r *gin.Engine) {
		r.GET("/ip", func(c *gin.Context) { got = c.ClientIP() })
	})
	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = "172.16.0.9:5000"
	req.Header.Set("X-Forwarded-For", "10.10.1.1")
	req.Header.Set("X-Real-IP", "10.10.1.2")
	r.ServeHTTP(httptest.NewRecorder(), req)
	if got != "172.16.0.9" {
		t.Errorf("ClientIP = %q, want 172.16.0.9", got)
	}
}
