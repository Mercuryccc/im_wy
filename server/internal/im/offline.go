package im

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"im/server/internal/ca"
	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/protocol"
	"im/server/internal/settings"
	"im/server/internal/signedmsg"
)

// 补传降级消息 sync.offline（docs/api/offline.md「补传 sync.offline」）。

const (
	offlineMaxItems = 100
)

// limitOffline 是补传入库的限额：持续每秒 20 条，和 msg.send 一样；突发 1000 条，留给恢复时集中补传。
// 按签名里的发送者计，谁交的都算他的，所以替别人补传的人不受影响。
var limitOffline = kv.Limit{Count: 1000, Per: 50 * time.Second}

// Certs 是设备证书模块（*ca.Service）。
type Certs interface {
	// Allow 检查这类终端是否参与降级。
	Allow(platform string) error
	// Cert 按序列号取签发过的设备证书；没有时返回 nil。
	Cert(ctx context.Context, serial string) (*ca.Cert, error)
}

// rejected 是一条降级消息被拒绝的原因（protocol.OfflineReject*）。
type rejected string

func (r rejected) Error() string { return "补传被拒绝：" + string(r) }

func (s *Service) handleSyncOffline(ctx context.Context, c *gateway.Conn, d json.RawMessage) (any, error) {
	var req protocol.OfflineSyncRequest
	if json.Unmarshal(d, &req) != nil {
		return nil, invalid("d", "invalid")
	}
	if _, busy := s.syncing.LoadOrStore(c, true); busy {
		return nil, fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "上一批还没处理完", map[string]any{"retry_after": 1})
	}
	defer s.syncing.Delete(c)
	return s.SyncOffline(ctx, c.Identity(), req)
}

// SyncOffline 按顺序处理 from 补传的一批降级消息。中途出错时整批返回错误，已入库的重传时按消息 ID 去重。
func (s *Service) SyncOffline(ctx context.Context, from gateway.Identity, req protocol.OfflineSyncRequest) (*protocol.OfflineSyncResponse, error) {
	if err := s.certs.Allow(from.Platform); err != nil {
		return nil, err
	}
	switch n := len(req.Items); {
	case n == 0:
		return nil, invalid("items", "required")
	case n > offlineMaxItems:
		return nil, invalid("items", "too_many")
	}
	resp := &protocol.OfflineSyncResponse{Results: make([]protocol.OfflineSyncResult, 0, len(req.Items))}
	for _, it := range req.Items {
		var r protocol.OfflineSyncResult
		err := s.syncOffline(ctx, from.UserID, it, &r)
		var why rejected
		if errors.As(err, &why) {
			r.Result, r.Reason = protocol.OfflineResultRejected, string(why)
			s.log.WarnContext(ctx, "拒绝补传的降级消息", "user_id", from.UserID, "device_id", from.DeviceID, "msg_id", r.ID, "reason", r.Reason)
		} else if err != nil {
			return nil, err
		}
		resp.Results = append(resp.Results, r)
	}
	return resp, nil
}

// syncOffline 处理一条，结果写进 r；被拒绝时返回 rejected。步骤的顺序同文档。
func (s *Service) syncOffline(ctx context.Context, submitter int64, it protocol.OfflineSyncItem, r *protocol.OfflineSyncResult) error {
	raw, m, id, hlc, err := parseOffline(it.Raw)
	r.ID, r.ConvID = m.ID, m.ConvID
	if err != nil {
		return err
	}
	if old, err := s.store.MessageByID(ctx, id); err == nil {
		return s.offlineExists(ctx, old, m, submitter, it.FileID, r)
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	sig, at, err := s.checkOfflineSig(ctx, raw, it.Sig, m, hlc)
	if err != nil {
		return err
	}
	st, err := s.settings.MessageSettings(ctx)
	if err != nil {
		return err
	}
	if r := st.MessageRetention; r.Enabled && at.Before(settings.RetentionCutoff(s.now(), r.KeepYears)) {
		return rejected(protocol.OfflineRejectRetentionExpired)
	}
	conv, sender, members, err := s.offlineConv(ctx, m, submitter, at)
	if err != nil {
		return err
	}
	msg := Message{ConvID: conv.ID, ID: id, SenderKind: protocol.SenderUser, SenderID: m.SenderID, SenderDeviceID: m.DeviceID,
		Kind: m.Kind, Origin: protocol.MsgOriginP2P}
	var mentions []int64
	if conv.MuteAll && sender.Role == protocol.ConvRoleMember {
		return rejected(protocol.OfflineRejectInvalidContent)
	}
	var attach prepareFunc
	if m.Kind == protocol.MsgKindText {
		msg.Content, msg.ContentText, mentions, err = s.offlineText(ctx, conv, sender, members, m)
	} else {
		msg.Content, msg.ContentText, attach, err = s.offlineFile(ctx, conv, sender, submitter, m, it.FileID)
	}
	if err != nil {
		return err
	}
	if err := s.limitOfflineSender(ctx, m.SenderID); err != nil {
		return err
	}
	msg.prepare = func(ctx context.Context, q *db.Queries, x *Message) error {
		if attach != nil {
			if err := attach(ctx, q, x); err != nil {
				return err
			}
		}
		return q.InsertMessageP2P(ctx, db.InsertMessageP2PParams{MsgID: x.ID[:], Raw: raw, Sig: sig, CertSerial: m.CertSerial, CreatedAt: x.CreatedAt})
	}
	stored, dup, err := s.store.Append(ctx, msg, mentions, func(x *Message) {
		now := s.now()
		x.HLC = s.clock.clamp(hlc, now)
		x.CreatedAt = now.UTC().Truncate(time.Millisecond)
	})
	if err != nil || dup { // 没有新入库的不算
		s.refundOfflineSender(ctx, m.SenderID)
	}
	if errors.Is(err, ErrNotFound) {
		return rejected(protocol.OfflineRejectConvNotFound)
	}
	if err != nil {
		return err
	}
	if dup { // 另一方同时补传了同一条，或者这个 ID 刚被占用
		return s.offlineExists(ctx, stored, m, submitter, it.FileID, r)
	}
	s.pusher.Push(members, protocol.FrameMsgPush, messageView(stored), nil)
	r.Result, r.Seq, r.HLC = protocol.OfflineResultCreated, stored.Seq, strconv.FormatInt(stored.HLC, 10)
	r.FileAttached = attach != nil
	return nil
}

// limitOfflineSender 给发送者算上一条新入库的。超出时 details 带上 sender_id：终端先交别人的，不用陪着等。
// 在写库以前算，免得拿着会话行锁等 Redis。
func (s *Service) limitOfflineSender(ctx context.Context, sender int64) error {
	err := s.rateLimit(ctx, "sync.offline", strconv.FormatInt(sender, 10), limitOffline, "补传得太快了，请稍后再试")
	var e *Error
	if errors.As(err, &e) {
		e.Body.Details["sender_id"] = sender
	}
	return err
}

// refundOfflineSender 还回算上的一条：几台终端同时补传同一条时都算过，只有一台入库。还不回去只是早一点被限，不影响这一条的结果。
func (s *Service) refundOfflineSender(ctx context.Context, sender int64) {
	if s.limiter == nil {
		return
	}
	if err := s.limiter.Refund(context.WithoutCancel(ctx), "sync.offline", strconv.FormatInt(sender, 10), limitOffline, s.now()); err != nil {
		s.log.WarnContext(ctx, "补传的限额没有还回去", "sender_id", sender, "err", err)
	}
}

// offlineExists 是消息 ID 已经有了的结果：同一个人在同一个会话里的才算同一条，否则返回 id_conflict，让终端留着原文，
// 也不把已有的那条在哪里告诉提交者。不比较内容：在线发过、没收到应答又转直连的会不一样。已有的消息还缺文件时顺便补上。
func (s *Service) offlineExists(ctx context.Context, old Message, m protocol.OfflineSignedMessage, submitter, fileID int64, r *protocol.OfflineSyncResult) (err error) {
	if old.SenderKind != protocol.SenderUser || old.SenderID != m.SenderID || old.ConvID != m.ConvID {
		return rejected(protocol.OfflineRejectIDConflict)
	}
	r.Result, r.ConvID, r.Seq, r.HLC = protocol.OfflineResultExists, old.ConvID, old.Seq, strconv.FormatInt(old.HLC, 10)
	r.FileAttached, err = s.offlineAttach(ctx, old, submitter, fileID)
	return err
}

// parseOffline 解出原始字节串和签名对象，检查必填字段；出错时 m 里是已经解析出来的字段。
func parseOffline(b64 string) (raw []byte, m protocol.OfflineSignedMessage, id MsgID, hlc uint64, err error) {
	bad := rejected(protocol.OfflineRejectBadFormat)
	raw, derr := base64.StdEncoding.DecodeString(b64)
	if derr != nil {
		return nil, m, id, 0, bad
	}
	m, ok := signedmsg.Parse(raw)
	if !ok {
		return nil, m, id, 0, bad
	}
	if id, ok = ParseMsgID(m.ID); !ok {
		m.ID = "" // 不把不合格的内容带进响应和日志
		return nil, m, id, 0, bad
	}
	hlc, herr := strconv.ParseUint(m.HLC, 10, 64)
	if herr != nil || hlc == 0 || m.V != protocol.OfflineSignedVersion || m.ConvID <= 0 || m.SenderID <= 0 || m.DeviceID == "" ||
		m.CertSerial == "" || !bytes.HasPrefix(m.Content, []byte("{")) ||
		!slices.Contains([]string{protocol.MsgKindText, protocol.MsgKindImage, protocol.MsgKindFile}, m.Kind) {
		return nil, m, id, 0, bad
	}
	return raw, m, id, hlc, nil
}

// checkOfflineSig 找证书、验签、核对证书在消息时间点上能不能用，返回签名和时间点：
// HLC 的毫秒部分，晚于现在时按现在算。
func (s *Service) checkOfflineSig(ctx context.Context, raw []byte, b64 string, m protocol.OfflineSignedMessage, hlc uint64) ([]byte, time.Time, error) {
	c, err := s.certs.Cert(ctx, m.CertSerial)
	if err != nil {
		return nil, time.Time{}, err
	}
	if c == nil || c.UserID != m.SenderID || c.DeviceID != m.DeviceID {
		return nil, time.Time{}, rejected(protocol.OfflineRejectCertUnknown)
	}
	sum := sha256.Sum256(raw)
	sig, derr := base64.StdEncoding.DecodeString(b64)
	if derr != nil || !ecdsa.VerifyASN1(c.PublicKey, sum[:], sig) {
		return nil, time.Time{}, rejected(protocol.OfflineRejectBadSignature)
	}
	at := time.UnixMilli(int64(hlc >> 16)) //nolint:gosec // 右移后只有 48 位
	if now := s.now(); at.After(now) {
		at = now
	}
	switch {
	case at.Before(c.NotBefore) || at.After(c.NotAfter.Add(ca.Grace)):
		return nil, at, rejected(protocol.OfflineRejectCertExpired)
	case c.RevokedAt != nil && !at.Before(*c.RevokedAt):
		return nil, at, rejected(protocol.OfflineRejectCertRevoked)
	}
	return sig, at, nil
}

// offlineConv 核对会话能补传，发送者和提交者在时间点 at 上是成员；返回会话、发送者现在的身份和在会话中的成员。
// 时间点是发送者自己写的，所以发送者已经离开时，只收仍在会话里的人代交的：这样的消息当时确实有人收到。
func (s *Service) offlineConv(ctx context.Context, m protocol.OfflineSignedMessage, submitter int64, at time.Time) (Conv, Member, []int64, error) {
	notFound := rejected(protocol.OfflineRejectConvNotFound)
	conv, err := s.store.Conv(ctx, m.ConvID)
	if errors.Is(err, ErrNotFound) {
		return conv, Member{}, nil, notFound
	}
	if err != nil {
		return conv, Member{}, nil, err
	}
	if conv.Type != protocol.ConvTypeDirect && conv.Type != protocol.ConvTypeGroup && conv.Type != protocol.ConvTypeSelf {
		return conv, Member{}, nil, notFound
	}
	members, err := s.store.ActiveMembers(ctx, conv.ID)
	if err != nil {
		return conv, Member{}, nil, err
	}
	if len(members) == 0 { // 群已解散
		return conv, Member{}, nil, notFound
	}
	sender, ok, err := s.memberAt(ctx, conv.ID, m.SenderID, at)
	if err != nil {
		return conv, sender, nil, err
	}
	if !ok {
		return conv, sender, nil, rejected(protocol.OfflineRejectNotMember)
	}
	left := sender.Status != protocol.ConvStatusActive
	if submitter == m.SenderID {
		if left {
			return conv, sender, nil, rejected(protocol.OfflineRejectNotMember)
		}
		return conv, sender, members, nil
	}
	by, ok, err := s.memberAt(ctx, conv.ID, submitter, at)
	if err != nil {
		return conv, sender, nil, err
	}
	if !ok || left && by.Status != protocol.ConvStatusActive {
		return conv, sender, nil, rejected(protocol.OfflineRejectSubmitterNotMember)
	}
	return conv, sender, members, nil
}

// memberAt 返回成员记录和在时间点 at 上是不是成员：最近一次入会不晚于 at，也没有在这之前离开。已离开的人按普通成员算身份。
func (s *Service) memberAt(ctx context.Context, convID, userID int64, at time.Time) (Member, bool, error) {
	m, err := s.store.Member(ctx, convID, userID)
	if errors.Is(err, ErrNotFound) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	ok := !m.JoinedAt.After(at)
	if m.Status != protocol.ConvStatusActive {
		m.Role = protocol.ConvRoleMember
		ok = ok && m.LeftAt != nil && !m.LeftAt.Before(at)
	}
	return m, ok, nil
}

// offlineText 按 msg.send 的规则校验并补全文字消息；引用的消息找不到时去掉引用。
func (s *Service) offlineText(ctx context.Context, conv Conv, sender Member, members []int64, m protocol.OfflineSignedMessage) (
	json.RawMessage, string, []int64, error) {
	var tc protocol.TextContent
	if json.Unmarshal(m.Content, &tc) != nil {
		return nil, "", nil, rejected(protocol.OfflineRejectInvalidContent)
	}
	q, err := s.offlineQuote(ctx, conv.ID, sender, tc.Quote)
	if err != nil {
		return nil, "", nil, err
	}
	tc.Quote = q
	b, err := json.Marshal(tc)
	if err != nil {
		return nil, "", nil, err
	}
	content, text, mentions, err := s.buildContent(ctx, conv, sender, members, protocol.MsgSendRequest{Kind: m.Kind, Content: b})
	var e *Error
	if errors.As(err, &e) {
		return nil, "", nil, rejected(protocol.OfflineRejectInvalidContent)
	}
	return content, text, mentions, err
}

// offlineQuote 补全引用；被引用的消息找不到、发送者看不到，或者不是签名里写的那个人发的时返回 nil。
func (s *Service) offlineQuote(ctx context.Context, convID int64, sender Member, in *protocol.MsgQuote) (*protocol.MsgQuote, error) {
	if in == nil {
		return nil, nil
	}
	q, err := s.quote(ctx, convID, sender, in.MsgID)
	var e *Error
	if errors.As(err, &e) || q != nil && in.SenderID != 0 && in.SenderID != q.SenderID {
		return nil, nil
	}
	return q, err
}

// clamp 返回降级消息入库的 HLC：不晚于服务端当前 HLC 的保留原值，晚于的改成服务端当前的。
func (c *hlcClock) clamp(h uint64, now time.Time) int64 {
	c.mu.Lock()
	cur := max(c.last, now.UnixMilli()<<16)
	if h <= math.MaxInt64 {
		if v := int64(h); v <= cur {
			c.last = max(c.last, v) // 之后的在线消息排在它后面
			c.mu.Unlock()
			return v
		}
	}
	c.mu.Unlock()
	return c.next(now)
}
