package auth

import (
	"context"
	"database/sql"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	revokedPoll   = 5 * time.Second
	revokedMargin = 2 * time.Minute // 往前多查一段，容忍事务提交得晚和两台服务器的时钟差
)

// WatchRevoked 在 im-server 里一直运行到 ctx 结束：imctl 重置内置管理员的密码时，令牌已经在数据库里吊销，
// 但已建立的长连接在本进程里，由这里推送 kicked 并断开。
func (s *Service) WatchRevoked(ctx context.Context) {
	st, ok := s.store.(*MySQLStore)
	if !ok {
		return
	}
	since := s.now()
	for {
		at := s.now()
		if err := s.kickRevoked(ctx, st, since.Add(-revokedMargin)); err == nil {
			since = at
		} else if ctx.Err() == nil {
			s.log.WarnContext(ctx, "检查内置管理员的登录是否被吊销失败，稍后再试", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(revokedPoll):
		}
	}
}

// kickRevoked 断开内置管理员在 since 之后被管理员下线、又没有重新登录的在线终端。
func (s *Service) kickRevoked(ctx context.Context, st *MySQLStore, since time.Time) error {
	ids, err := st.q.ListBuiltinRevokedDevices(ctx, db.ListBuiltinRevokedDevicesParams{RevokedAt: sql.NullTime{Time: since, Valid: true},
		RevokeReason: sql.NullString{String: protocol.WSKickAdmin, Valid: true}, ExpiresAt: s.now()})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !s.notifier.Online(id) {
			continue
		}
		s.notifier.Kick(id, protocol.WSKickAdmin, kickMsg(protocol.WSKickAdmin, ""))
		if st.certs != nil {
			st.certs.CertsRevoked()
		}
	}
	return nil
}
