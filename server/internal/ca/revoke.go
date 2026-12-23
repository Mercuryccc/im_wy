package ca

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"time"

	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

const (
	crlCheck    = time.Minute     // 没有收到通知也查一次吊销列表有没有变
	crlInterval = 2 * time.Second // 连续吊销时两次推送的最小间隔，中间的变化合并推
	crlCacheTTL = time.Minute     // 版本号没变时，多久重新去掉一次过期的证书
	maxLANAddrs = 16
)

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: true} }

// Gateway 是推送要用的网关方法（*gateway.Server）。
type Gateway interface {
	OnlineDevices() []gateway.Identity
	PushDevices(deviceIDs []string, t string, d any)
}

// RevokeCerts 在账号模块吊销会话的事务里，吊销这个会话所属终端全部还能用的证书，返回有没有吊销。实现 auth.Certs。
func (s *Service) RevokeCerts(ctx context.Context, q *db.Queries, sessionID []byte, at time.Time, reason string) (bool, error) {
	d, err := q.GetSessionDevice(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	n, err := q.RevokeDeviceCerts(ctx, db.RevokeDeviceCertsParams{RevokedAt: nullTime(at),
		RevokeReason: sql.NullString{String: reason, Valid: true}, UserID: d.UserID, DeviceID: d.DeviceID, NotAfter: at.Add(-Grace)})
	if err != nil || n == 0 {
		return false, err
	}
	return true, q.SetDeviceCert(ctx, db.SetDeviceCertParams{UpdatedAt: at, ID: d.DeviceID})
}

// RevokeUserCerts 吊销账号全部终端还能用的证书，deviceID 不为空时只吊销这一个终端的，返回有没有吊销。实现 auth.Certs。
func (s *Service) RevokeUserCerts(ctx context.Context, q *db.Queries, userID int64, deviceID string, at time.Time, reason string) (bool, error) {
	n, err := q.RevokeUserCerts(ctx, db.RevokeUserCertsParams{RevokedAt: nullTime(at), RevokeReason: sql.NullString{String: reason, Valid: true},
		UserID: userID, DeviceID: deviceID, NotAfter: at.Add(-Grace)})
	if err != nil || n == 0 {
		return false, err
	}
	return true, q.ClearUserDeviceCerts(ctx, db.ClearUserDeviceCertsParams{UpdatedAt: at, UserID: userID, DeviceID: deviceID})
}

// BumpCRL 把吊销列表的版本号加 1，在同一事务的最后调用：版本号只有一行，最后才锁，免得几个下线事务互相等待。
func (s *Service) BumpCRL(ctx context.Context, q *db.Queries, at time.Time) error {
	return q.BumpCRL(ctx, at)
}

// CertsRevoked 在吊销提交后调用，让 Run 尽快把新列表推给在线终端，并从地址表里去掉。
func (s *Service) CertsRevoked() {
	s.peersChanged()
	select {
	case s.crlDirty <- struct{}{}:
	default: // 已经有一次在等，会带上这次的变化
	}
}

// CRL 返回当前的吊销列表：没过期（含宽限）的已吊销证书。
func (s *Service) CRL(ctx context.Context) (*protocol.CACRLResponse, error) {
	// 先取版本号再取列表：中间又有吊销时，列表只会比版本号新，终端随后还会收到下一版。
	st, err := s.q.GetCRLState(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return &protocol.CACRLResponse{UpdatedAt: s.a.device.cert.NotBefore.UTC(), Revoked: []protocol.CARevokedCert{}}, nil
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	s.crlMu.Lock()
	cached, at := s.crl, s.crlAt
	s.crlMu.Unlock()
	if cached != nil && cached.CRLNumber == st.CrlNumber && now.Sub(at) < crlCacheTTL {
		return cached, nil
	}
	rows, err := s.q.ListRevokedCerts(ctx, now.Add(-Grace))
	if err != nil {
		return nil, err
	}
	out := &protocol.CACRLResponse{CRLNumber: st.CrlNumber, UpdatedAt: st.UpdatedAt.UTC(), Revoked: make([]protocol.CARevokedCert, 0, len(rows))}
	for _, r := range rows {
		out.Revoked = append(out.Revoked, protocol.CARevokedCert{Serial: r.Serial, UserID: r.UserID, DeviceID: r.DeviceID,
			RevokedAt: r.RevokedAt.Time.UTC(), Reason: r.RevokeReason.String})
	}
	s.crlMu.Lock()
	s.crl, s.crlAt = out, now
	s.crlMu.Unlock()
	return out, nil
}

func (s *Service) pushCRL(to []string, l *protocol.CACRLResponse) {
	s.gw.PushDevices(to, protocol.FrameEventPush, protocol.CACRLEvent{Kind: protocol.EventCACRL, CRLNumber: l.CRLNumber,
		UpdatedAt: l.UpdatedAt, Revoked: l.Revoked})
}

// onlineP2P 是在线的、参与降级的终端。
func (s *Service) onlineP2P() []gateway.Identity {
	all := s.gw.OnlineDevices()
	out := all[:0]
	for _, d := range all {
		if s.platforms[d.Platform] {
			out = append(out, d)
		}
	}
	return out
}

// Connected 在终端认证成功后调用：记下参与降级的终端上报的地址，给它推吊销列表和全量地址表。出错只记日志，不影响连接。
func (s *Service) Connected(ctx context.Context, id gateway.Identity, req protocol.WSAuthRequest) {
	if s.Allow(id.Platform) != nil {
		return
	}
	addrs, port := lanAddrs(req.LanAddrs), req.P2PPort
	if port <= 0 || port > 65535 {
		port = defaultP2PPort
	}
	if err := s.q.SetDeviceP2P(ctx, db.SetDeviceP2PParams{LanAddrs: addrs, P2pPort: uint16(port), //nolint:gosec // 上面限定了范围
		UpdatedAt: s.now().UTC(), ID: id.DeviceID}); err != nil {
		s.log.WarnContext(ctx, "记录终端的局域网地址失败", "device_id", id.DeviceID, "err", err)
	}
	if s.peers != nil {
		s.peers.connected(id)
	}
	l, err := s.CRL(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "取吊销列表失败", "device_id", id.DeviceID, "err", err)
		return
	}
	s.pushCRL([]string{id.DeviceID}, l)
}

// lanAddrs 留下能直连的 IPv4 地址（去掉回环、链路本地、组播等，最多 16 个），编成 JSON；一个都没有时返回 nil。
func lanAddrs(in []string) json.RawMessage {
	var out []string
	for _, s := range in {
		a, err := netip.ParseAddr(s)
		if err != nil || !a.Is4() || !a.IsGlobalUnicast() || slices.Contains(out, a.String()) {
			continue
		}
		if out = append(out, a.String()); len(out) == maxLANAddrs {
			break
		}
	}
	if out == nil {
		return nil
	}
	b, _ := json.Marshal(out)
	return b
}

// Run 把吊销列表和地址表的变化推给在线的参与降级的终端，直到 ctx 结束。没有生成证书时直接返回。
func (s *Service) Run(ctx context.Context) {
	if s.a == nil {
		return
	}
	if s.peers != nil {
		done := make(chan struct{})
		go func() { s.peers.run(ctx); close(done) }()
		defer func() { <-done }()
	}
	t := time.NewTicker(crlCheck)
	defer t.Stop()
	var last int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.crlDirty:
		}
		l, err := s.CRL(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.log.ErrorContext(ctx, "取吊销列表失败，稍后再试", "err", err)
			}
			continue
		}
		if l.CRLNumber <= last {
			continue
		}
		var to []string
		for _, d := range s.onlineP2P() {
			to = append(to, d.DeviceID)
		}
		s.pushCRL(to, l)
		last = l.CRLNumber
		select {
		case <-ctx.Done():
			return
		case <-time.After(crlInterval):
		}
	}
}
