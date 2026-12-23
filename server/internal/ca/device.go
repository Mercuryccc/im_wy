package ca

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

const (
	deviceTTL  = 7 * 24 * time.Hour // 设备证书有效期
	renewAfter = 24 * time.Hour     // 建议的续期间隔
	// Grace 是设备证书过期后还能用于直连和补传的时间（docs/api/offline.md）。
	Grace = 3 * 24 * time.Hour
)

// Device 是发出请求的终端，取自访问令牌。
type Device struct {
	UserID    int64
	DeviceID  string
	Platform  string
	SessionID []byte
}

// Config 是 Service 的依赖。Authority 为 nil 表示还没有生成证书，接口都返回 unavailable。
type Config struct {
	Authority *Authority
	DB        *sql.DB
	// Platforms 是参与降级的终端类型，其他终端调用时返回 p2p_not_allowed。
	Platforms []string
	// Gateway 给在线终端推送。
	Gateway Gateway
	// Org 取当前的组织快照，算地址表的范围用；为 nil 时不推地址表。
	Org func(context.Context) (*org.Snapshot, error)
	Now func() time.Time
	Log *slog.Logger
}

// Service 签发和吊销设备证书，给在线终端推送吊销列表和地址表。
type Service struct {
	a         *Authority
	conn      *sql.DB
	q         *db.Queries
	platforms map[string]bool
	gw        Gateway
	issuer    []byte // 现在的设备 CA 证书的 SHA-256
	peers     *peers // 不推地址表时为 nil
	now       func() time.Time
	log       *slog.Logger

	crlDirty chan struct{}
	crlMu    sync.Mutex
	crl      *protocol.CACRLResponse // 最近一次取的列表和时间；内容不再改
	crlAt    time.Time
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{a: cfg.Authority, conn: cfg.DB, q: db.New(cfg.DB), platforms: map[string]bool{},
		gw: cfg.Gateway, now: cfg.Now, log: cfg.Log, crlDirty: make(chan struct{}, 1)}
	for _, p := range cfg.Platforms {
		s.platforms[p] = true
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.a != nil {
		sum := sha256.Sum256(s.a.device.cert.Raw)
		s.issuer = sum[:]
		if cfg.Org != nil {
			s.peers = newPeers(s, cfg.Org)
		}
	}
	return s
}

// peersChanged 通知地址表重算：证书换了、吊销了，或组织有变化。
func (s *Service) peersChanged() {
	if s.peers != nil {
		s.peers.changed()
	}
}

// OrgChanged 在组织、可见性规则或账号状态变化后调用。实现 org.Notifier 的同名方法。
func (s *Service) OrgChanged(context.Context) { s.peersChanged() }

// GroupChanged 在建群、解散和群成员变化后调用。
func (s *Service) GroupChanged(convID int64) {
	if s.peers != nil {
		s.peers.groupChanged(convID)
	}
}

// Error 是返回给客户端的业务错误。实现 gateway.ProtocolError。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string                 { return "ca: " + e.Body.Code }
func (e *Error) ProtocolError() protocol.Error { return e.Body }

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

// Allow 检查这类终端是否参与降级，不参与时返回 p2p_not_allowed；还没有生成证书时返回 unavailable。
func (s *Service) Allow(platform string) error {
	if !s.platforms[platform] {
		return fail(http.StatusForbidden, protocol.CodeCAP2PNotAllowed, "本终端不参与降级模式", map[string]any{"platform": platform})
	}
	if s.a == nil {
		return fail(http.StatusServiceUnavailable, protocol.CodeUnavailable, "服务器还没有生成内网证书", nil)
	}
	return nil
}

// Issue 按证书请求 csr（PEM）给终端 d 签发设备证书并记下来。证书里的用户和设备取自 d，请求里的 Subject 和扩展一律忽略。
func (s *Service) Issue(ctx context.Context, d Device, csr string) (*protocol.CADeviceCertResponse, error) {
	if err := s.Allow(d.Platform); err != nil {
		return nil, err
	}
	pub := parseCSR(csr)
	if pub == nil {
		return nil, fail(http.StatusBadRequest, protocol.CodeCAInvalidCSR, "证书请求无法解析、公钥不是 ECDSA P-256，或自签名无效", nil)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC().Truncate(time.Second) // 证书里的时间只到秒，库里和它一致
	cert, err := create(&x509.Certificate{
		Subject:     pkix.Name{CommonName: fmt.Sprintf("%d/%s", d.UserID, d.DeviceID)},
		NotBefore:   now.Add(-backdate),
		NotAfter:    now.Add(deviceTTL),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		URIs: []*url.URL{{Scheme: "urn", Opaque: fmt.Sprintf("im:user:%d", d.UserID)},
			{Scheme: "urn", Opaque: "im:device:" + d.DeviceID}},
	}, pub, s.a.device, nil)
	if err != nil {
		return nil, err
	}
	serial := fmt.Sprintf("%032x", cert.SerialNumber)
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	// 令牌校验之后终端可能刚被下线：会话已吊销就不签，否则下线后还留着一张没吊销的证书。
	if _, err := q.ShareSession(ctx, db.ShareSessionParams{ID: d.SessionID, ExpiresAt: now}); errors.Is(err, sql.ErrNoRows) {
		return nil, fail(http.StatusUnauthorized, protocol.CodeUnauthorized, "登录已失效，请重新登录", nil)
	} else if err != nil {
		return nil, err
	}
	if err := q.InsertDeviceCert(ctx, db.InsertDeviceCertParams{Serial: serial, UserID: d.UserID, DeviceID: d.DeviceID, PublicKey: der,
		Issuer: s.issuer, NotBefore: cert.NotBefore, NotAfter: cert.NotAfter, CreatedAt: now}); err != nil {
		return nil, err
	}
	if err := q.SetDeviceCert(ctx, db.SetDeviceCertParams{CertSerial: sql.NullString{String: serial, Valid: true},
		CertExpiresAt: sql.NullTime{Time: cert.NotAfter, Valid: true}, UpdatedAt: now, ID: d.DeviceID}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.peersChanged()
	s.log.InfoContext(ctx, "已签发设备证书", "user_id", d.UserID, "device_id", d.DeviceID, "serial", serial)
	return &protocol.CADeviceCertResponse{Cert: string(encodeCert(cert)), Chain: []string{string(encodeCert(s.a.device.cert))},
		Serial: serial, NotBefore: cert.NotBefore.UTC(), NotAfter: cert.NotAfter.UTC(), RenewAfter: now.Add(renewAfter)}, nil
}

// parseCSR 解析 PEM 格式的 PKCS#10 证书请求，校验自签名和公钥类型；不合格时返回 nil。
func parseCSR(s string) *ecdsa.PublicKey {
	block, _ := pem.Decode([]byte(s))
	if block == nil || block.Type != "CERTIFICATE REQUEST" && block.Type != "NEW CERTIFICATE REQUEST" {
		return nil
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		return nil
	}
	pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil
	}
	return pub
}

// Cert 是一张签发过的设备证书。
type Cert struct {
	UserID    int64
	DeviceID  string
	PublicKey *ecdsa.PublicKey
	NotBefore time.Time
	NotAfter  time.Time
	RevokedAt *time.Time // 没吊销时为 nil
}

// Cert 按序列号取签发记录，没有时返回 nil；过期的也有。实现 im.Certs。
func (s *Service) Cert(ctx context.Context, serial string) (*Cert, error) {
	r, err := s.q.GetDeviceCert(ctx, serial)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pub, err := x509.ParsePKIXPublicKey(r.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("证书 %s 的公钥读不出来：%w", serial, err)
	}
	key, ok := pub.(*ecdsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("证书 %s 的公钥不是 ECDSA", serial)
	}
	c := &Cert{UserID: r.UserID, DeviceID: r.DeviceID, PublicKey: key, NotBefore: r.NotBefore, NotAfter: r.NotAfter}
	if r.RevokedAt.Valid {
		c.RevokedAt = &r.RevokedAt.Time
	}
	return c, nil
}
