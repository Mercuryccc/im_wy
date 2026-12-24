package monitor

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/health"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/version"
)

// 运维接口（docs/api/http/monitor.md「运维接口」）：给同一台服务器上的 imctl 用，只在 Unix 套接字上提供，凭令牌访问。

const (
	opsBodyBytes = 1 << 20
	opsTokenMin  = 32 // 令牌至少这么长，免得把空文件当成令牌
	dataDisk     = "data_disk"
	elastic      = "elasticsearch"
)

// LoadOpsToken 读运维接口的令牌：数据目录下的 keys/ops-token，由 imctl install 生成。
func LoadOpsToken(dataDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, "keys", "ops-token")) //nolint:gosec // 目录来自配置，文件名是写死的
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(raw))
	if len(token) < opsTokenMin {
		return "", fmt.Errorf("keys/ops-token 里的令牌不足 %d 个字符", opsTokenMin)
	}
	return token, nil
}

// ListenOps 在 Unix 套接字 path 上监听，上次留下的套接字文件先删掉。
func ListenOps(path string) (net.Listener, error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if u, ok := l.(*net.UnixListener); ok {
		u.SetUnlinkOnClose(false) // 重启时新的进程可能已经在同一个地址上监听，不能删掉它的
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

// OpsHandler 是运维接口的 HTTP 层。
type OpsHandler struct {
	svc   *Service
	token [sha256.Size]byte
	parts *health.Checker // 不计入就绪的几项
}

// NewOpsHandler 返回 OpsHandler。
func NewOpsHandler(svc *Service, token string) *OpsHandler {
	h := &OpsHandler{svc: svc, token: sha256.Sum256([]byte(token))}
	checks := []health.Check{{Name: dataDisk, Probe: func(context.Context) error { return probeDisk(svc.DataDir) }}}
	if svc.Index != nil {
		checks = append([]health.Check{{Name: elastic, Probe: h.probeIndex}}, checks...)
	}
	h.parts = health.New(checks...)
	return h
}

// Register 挂上路由。只能挂在 ListenOps 的服务上，不能挂到 443。
func (h *OpsHandler) Register(r *gin.Engine) {
	g := r.Group("/api/v1/ops", h.auth)
	g.GET("/health", ops(h, http.StatusOK, func(ctx context.Context, _ *gin.Context) (any, error) { return h.health(ctx), nil }))
	g.GET("/metrics", ops(h, http.StatusOK, func(ctx context.Context, _ *gin.Context) (any, error) { return h.svc.Overview(ctx) }))
	g.PUT("/cluster", ops(h, http.StatusNoContent, func(ctx context.Context, c *gin.Context) (any, error) {
		var req protocol.MonitorClusterReport
		if err := bindBody(c, &req, opsBodyBytes); err != nil {
			return nil, err
		}
		return nil, h.svc.ReportCluster(ctx, req)
	}))
	g.POST("/backups", ops(h, http.StatusCreated, func(ctx context.Context, c *gin.Context) (any, error) {
		var req protocol.MonitorBackupStartRequest
		if err := bindJSON(c, &req); err != nil {
			return nil, err
		}
		return h.svc.StartBackup(ctx, req)
	}))
	g.PATCH("/backups/:backup_id", ops(h, http.StatusOK, func(ctx context.Context, c *gin.Context) (any, error) {
		var id int64
		var req protocol.MonitorBackupReport
		if err := errors.Join(bindBackupID(c, &id), bindBody(c, &req, opsBodyBytes)); err != nil {
			return nil, err
		}
		return h.svc.UpdateBackup(ctx, id, req)
	}))
	g.POST("/events", ops(h, http.StatusNoContent, func(ctx context.Context, c *gin.Context) (any, error) {
		var req protocol.MonitorOpsEvent
		if err := bindJSON(c, &req); err != nil {
			return nil, err
		}
		return nil, h.svc.OpsEvent(ctx, req)
	}))
}

// auth 检查令牌。
func (h *OpsHandler) auth(c *gin.Context) {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	got := sha256.Sum256([]byte(token))
	if !ok || subtle.ConstantTimeCompare(got[:], h.token[:]) != 1 {
		httpapi.WriteError(c, http.StatusUnauthorized, protocol.Error{Code: protocol.CodeUnauthorized, Msg: "令牌不对"})
	}
}

// ops 调用 fn，成功时用状态 status 写出结果；204 没有响应体。
func ops(h *OpsHandler, status int, fn func(context.Context, *gin.Context) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		body, err := fn(c.Request.Context(), c)
		h.svc.write(c, status, body, err)
	}
}

// degraded 是能用但不健康。
type degraded string

func (d degraded) Error() string { return string(d) }

func (h *OpsHandler) probeIndex(ctx context.Context) error {
	st, _, err := h.svc.searchStatus(ctx)
	switch {
	case err != nil:
		return err
	case st.Health == protocol.MonitorESGreen:
		return nil
	case st.Health == protocol.MonitorESYellow:
		return degraded("yellow：有分片没有分配")
	}
	return errors.New(st.Health)
}

// probeDisk 试着往数据目录里写一个文件；写得进去、但已经用到告警线以上的算不健康。
func probeDisk(dir string) error {
	f, err := os.CreateTemp(filepath.Join(dir, "tmp"), "health-*")
	if err != nil {
		return err
	}
	_, err = f.WriteString("ok")
	if err = errors.Join(err, f.Close(), os.Remove(f.Name())); err != nil {
		return err
	}
	if d, err := diskUsage(dir); err == nil && d.UsedPercent > diskBad {
		return degraded(fmt.Sprintf("已用 %.0f%%", d.UsedPercent))
	}
	return nil
}

// health 是逐项的健康检查。
func (h *OpsHandler) health(ctx context.Context) *protocol.MonitorHealthResponse {
	main := h.svc.Health.Check(ctx)
	out := &protocol.MonitorHealthResponse{Status: protocol.MonitorReady, Version: version.Version, CheckedAt: main.CheckedAt.UTC()}
	if !main.Ready {
		out.Status = protocol.MonitorNotReady
	}
	for _, r := range append(append([]health.Result{}, main.Results...), h.parts.Check(ctx).Results...) {
		c := protocol.MonitorComponent{Name: r.Name, Status: protocol.MonitorComponentOK, Required: r.Required, LatencyMs: int(r.Latency / time.Millisecond)}
		var d degraded
		switch {
		case r.Err == nil:
		case errors.As(r.Err, &d):
			c.Status, c.Msg = protocol.MonitorComponentDegraded, string(d)
		case errors.Is(r.Err, health.ErrTimeout), errors.Is(r.Err, context.DeadlineExceeded):
			c.Status, c.Msg = protocol.MonitorComponentDown, "检查超时"
		case r.Name == dataDisk:
			c.Status, c.Msg = protocol.MonitorComponentDown, "数据目录写不进去"
		default: // 错误里可能有连接地址，不写出去
			c.Status, c.Msg = protocol.MonitorComponentDown, "连不上"
		}
		out.Components = append(out.Components, c)
	}
	return out
}
