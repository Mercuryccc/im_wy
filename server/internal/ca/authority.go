package ca

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"math"
	"sync/atomic"
	"time"

	"im/server/internal/protocol"
)

// serverCheck 是检查服务器证书的间隔：换上 imctl 新签的，快到期时续期。
const serverCheck = time.Hour

// Authority 是 im-server 用的证书：根证书、签设备证书用的设备 CA，和自动续期的服务器证书。
type Authority struct {
	dir     string
	root    *x509.Certificate
	service *pair
	device  *pair
	server  atomic.Pointer[tls.Certificate]
	now     func() time.Time
	log     *slog.Logger
}

// Open 读出数据目录里的证书，服务器证书快到期时先续期；还没有生成过时返回 ErrNotInitialized。不读根 CA 的私钥。
func Open(dataDir string, now func() time.Time, log *slog.Logger) (*Authority, error) {
	a := &Authority{dir: caDir(dataDir), now: now, log: log}
	if a.now == nil {
		a.now = time.Now
	}
	if a.log == nil {
		a.log = slog.Default()
	}
	var err error
	if a.root, err = loadCert(a.dir, rootName); err != nil {
		return nil, err
	}
	if a.service, err = loadPair(a.dir, serviceName); err != nil {
		return nil, err
	}
	if a.device, err = loadPair(a.dir, deviceName); err != nil {
		return nil, err
	}
	for name, p := range map[string]*pair{serviceName: a.service, deviceName: a.device} {
		if err := p.cert.CheckSignatureFrom(a.root); err != nil {
			return nil, fmt.Errorf("%s 不是现在的根 CA 签发的：%w", name, err)
		}
	}
	if err := a.refreshServer(); err != nil {
		if a.server.Load() == nil {
			return nil, err
		}
		a.log.Error("服务器证书没有续上，先用现在的", "err", err) // 不影响启动
	}
	return a, nil
}

// Public 读出根证书和服务器地址（服务器证书里的第一个主机名加 httpsAddr 的端口），给 im-worker 用：不管续期，也不读 CA 的私钥。
// 还没有生成过时返回 ErrNotInitialized。
func Public(dataDir, httpsAddr string) (root *x509.Certificate, address string, err error) {
	dir := caDir(dataDir)
	if root, err = loadCert(dir, rootName); err != nil {
		return nil, "", err
	}
	c, err := readServer(dir)
	if err != nil {
		return nil, "", err
	}
	return root, publicAddress(c.Leaf, httpsAddr), nil
}

// refreshServer 从磁盘重新读服务器证书，剩余有效期不到 30 天时按原来的主机名和 IP 续期。
func (a *Authority) refreshServer() error {
	c, err := readServer(a.dir)
	if err != nil {
		return err
	}
	if now := a.now(); c.Leaf.NotAfter.Sub(now) < serverRenew {
		if err := writeServer(a.dir, a.service, hostsOf(c.Leaf), now); err != nil {
			a.server.Store(c) // 续不了先用旧的
			return fmt.Errorf("服务器证书续期：%w", err)
		}
		if c, err = readServer(a.dir); err != nil {
			return err
		}
		a.log.Info("服务器证书已续期", "not_after", c.Leaf.NotAfter)
	}
	a.server.Store(c)
	return nil
}

// Run 每小时检查一次服务器证书，直到 ctx 结束。
func (a *Authority) Run(ctx context.Context) {
	t := time.NewTicker(serverCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := a.refreshServer(); err != nil {
				a.log.Error("检查服务器证书失败，继续用现在的", "err", err)
			}
		}
	}
}

// Certs 是各证书的到期情况（docs/api/http/monitor.md 的 certs）。
func (a *Authority) Certs(now time.Time) []protocol.MonitorCert {
	view := func(name, label string, c *x509.Certificate) protocol.MonitorCert {
		return protocol.MonitorCert{Name: name, Label: label, Subject: c.Subject.String(), NotAfter: c.NotAfter.UTC(),
			DaysLeft: int(math.Floor(c.NotAfter.Sub(now).Hours() / 24))}
	}
	return []protocol.MonitorCert{
		view(protocol.MonitorCertHTTPS, "服务器 HTTPS 证书", a.server.Load().Leaf),
		view(protocol.MonitorCertRootCA, "内网根证书", a.root),
		view(protocol.MonitorCertDeviceCA, "签发终端证书的 CA", a.device.cert),
	}
}
