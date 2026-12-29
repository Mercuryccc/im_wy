package file

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

const (
	ticketTTL     = 5 * time.Minute
	ticketPrefix  = "dt_"
	auditMergeTTL = 10 * time.Minute // 同一终端对同一文件 10 分钟内的下载、预览只记一条
	limitTicket   = "file.ticket"
	auditMergeKey = "file:audit:"
	ticketKind    = "download"
	auditDownload = "file.download"
	auditPreview  = "file.preview"
)

var limitTicketRate = kv.Limit{Count: 60, Per: time.Minute} // 申请下载票据：每人每分钟 60 次

// KV 是下载票据和操作日志合并要用的 Redis 操作，由 kv.Client 实现。
type KV interface {
	PutOnce(ctx context.Context, kind, code, value string, ttl time.Duration) error
	TakeOnce(ctx context.Context, kind, code string) (string, bool, error)
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	Get(ctx context.Context, key string) (value string, ok bool, err error)
	AddWithin(ctx context.Context, key string, delta int64, ttl time.Duration) error
}

// Auditor 写操作日志（docs/api/http/audit.md），由操作日志模块实现；不设时写进服务日志。
type Auditor interface {
	Record(ctx context.Context, e auth.AuditEntry)
}

func errFileNotFound() error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "文件不存在", nil)
}

// access 取出 userID 有权访问的文件（files.md「访问权限」），每次请求都重新判断。无权访问的一律 not_found；
// 有权访问、但所在消息已撤回或已过保留期的是 file_gone。管理员在这里没有额外权限。
func (s *Service) access(ctx context.Context, userID, fileID int64) (db.GetFileRow, error) {
	f, err := s.q.GetFile(ctx, db.GetFileParams{UserID: userID, ID: fileID})
	if errors.Is(err, sql.ErrNoRows) {
		return f, s.expired(ctx, userID, fileID)
	} else if err != nil {
		return f, err
	}
	own := f.UploaderKind == protocol.SenderUser && f.UploaderID == userID
	ok := false
	switch f.Purpose {
	case protocol.FilePurposeChat:
		if !f.MsgID.Valid {
			ok = own // 还没被消息引用：只有上传人
			break
		}
		if !f.MsgSeq.Valid || !f.MemberStatus.Valid {
			break
		}
		ok = sees(f.MemberStatus.String, f.MsgSeq.Int64, f.JoinedSeq.Int64, f.LeftSeq.Int64)
	case protocol.FilePurposeSticker:
		ok = own // 收藏的表情只有收藏它的人
	case protocol.FilePurposeSpace:
		if s.spaces != nil {
			if ok, err = s.spaces.CanReadFile(ctx, userID, f.SpaceID.Int64, f.ID, own); err != nil {
				return f, err
			}
		}
	case protocol.FilePurposeNotice: // 发布人就是上传人，撤回后仍能访问
		ok = own || f.AnnReadable.Bool
	} // 头像不经本模块访问；open 只由开放接口使用
	if !ok {
		return f, errFileNotFound()
	}
	if f.RecalledAt.Valid {
		return f, errRecalled()
	}
	return f, nil
}

func errRecalled() error {
	return fail(http.StatusGone, protocol.CodeFileGone, "所在消息已撤回", map[string]any{"reason": protocol.FileGoneRecalled})
}

// sees 报告成员能不能看到会话里序号为 seq 的消息。
func sees(status string, seq, joined, left int64) bool {
	switch status {
	case protocol.ConvStatusActive: // 入群前的消息看不到
		return seq > joined
	case protocol.ConvStatusDissolved: // 解散时的成员仍能访问解散前的消息
		return seq > joined && seq <= left
	}
	return false // 退群、被移出后不能访问
}

// expired 是文件记录已经不在时的错误：按保留期删掉、原来能访问的是 file_gone，其他的都是 not_found。
func (s *Service) expired(ctx context.Context, userID, fileID int64) error {
	x, err := s.q.GetExpiredFile(ctx, db.GetExpiredFileParams{UserID: userID, ID: fileID})
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && !sees(x.Status, x.Seq, x.JoinedSeq, x.LeftSeq.Int64):
		return errFileNotFound()
	case err != nil:
		return err
	case x.RecalledAt.Valid:
		return errRecalled()
	}
	return fail(http.StatusGone, protocol.CodeFileGone, "文件已过保留期", map[string]any{"reason": protocol.FileGoneExpired})
}

// Info 是文件信息（files.md「GET /api/v1/files/{file_id}」）。
func (s *Service) Info(ctx context.Context, userID, fileID int64) (*protocol.FileInfo, error) {
	f, err := s.access(ctx, userID, fileID)
	if err != nil {
		return nil, err
	}
	v := s.fileInfo(f)
	return &v, nil
}

type ticketValue struct {
	FileID    int64  `json:"file_id"`
	UserID    int64  `json:"user_id"`
	DeviceID  string `json:"device_id"`
	SessionID []byte `json:"session_id"`
}

// Ticket 签发一次性下载票据（files.md「POST /api/v1/files/{file_id}/download-ticket」）：存 Redis，5 分钟内用一次。
func (s *Service) Ticket(ctx context.Context, userID int64, deviceID string, sessionID []byte, fileID int64) (*protocol.FileDownloadTicketResponse, error) {
	if err := s.rateLimit(ctx, limitTicket, strconv.FormatInt(userID, 10), limitTicketRate, "too_frequent"); err != nil {
		return nil, err
	}
	if _, err := s.access(ctx, userID, fileID); err != nil {
		return nil, err
	}
	if s.kv == nil {
		return nil, errors.New("file: 没有接 Redis，不能签发下载票据")
	}
	v, _ := json.Marshal(ticketValue{FileID: fileID, UserID: userID, DeviceID: deviceID, SessionID: sessionID})
	ticket := ticketPrefix + kv.NewCode()
	if err := s.kv.PutOnce(ctx, ticketKind, ticket, string(v), ticketTTL); err != nil {
		return nil, err
	}
	return &protocol.FileDownloadTicketResponse{Ticket: ticket,
		URL:       fmt.Sprintf("/api/v1/files/%d/download?ticket=%s", fileID, ticket),
		ExpiresAt: s.now().UTC().Add(ticketTTL).Truncate(time.Millisecond)}, nil
}

// UseTicket 取用下载票据，返回签发人；票据无效、过期、已用过或不是这个文件的回 download_ticket_invalid。
// 签发以后账号停用了、那次登录已经退出或被下线的也不行。取用即作废，之后照常按签发人的身份校验权限。
func (s *Service) UseTicket(ctx context.Context, ticket string, fileID int64) (userID int64, deviceID string, err error) {
	bad := fail(http.StatusForbidden, protocol.CodeFileDownloadTicketInvalid, "下载链接已失效，请重新下载", nil)
	if s.kv == nil || len(ticket) <= len(ticketPrefix) || ticket[:len(ticketPrefix)] != ticketPrefix {
		return 0, "", bad
	}
	raw, ok, err := s.kv.TakeOnce(ctx, ticketKind, ticket)
	if err != nil {
		return 0, "", err
	}
	var v ticketValue
	if !ok || json.Unmarshal([]byte(raw), &v) != nil || v.FileID != fileID {
		return 0, "", bad
	}
	live, err := s.q.SessionLive(ctx, db.SessionLiveParams{ID: v.SessionID, ExpiresAt: s.now()})
	if err != nil {
		return 0, "", err
	}
	if !live {
		return 0, "", bad
	}
	return v.UserID, v.DeviceID, nil
}

// auditedKeys 是 Redis 不可用时记过操作日志的键，和什么时候到期。
type auditedKeys struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// first 报告 key 在 auditMergeTTL 内是不是第一次，顺手清掉到期的。
func (a *auditedKeys) first(key string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, t := range a.until {
		if !now.Before(t) {
			delete(a.until, k)
		}
	}
	if _, ok := a.until[key]; ok {
		return false
	}
	if a.until == nil {
		a.until = map[string]time.Time{}
	}
	a.until[key] = now.Add(auditMergeTTL)
	return true
}

// audit 记下载、预览的操作日志：同一终端对同一文件 10 分钟内的后续请求（Range 续传、PDF.js 区间请求）只记一条。
// Redis 不可用时在本进程的内存里合并：桌面端下载每 8 MB 发一个请求，照记的话一个 4 GB 的文件要记 512 条。
// 不记文件内容、票据和令牌。
func (s *Service) audit(ctx context.Context, action string, userID int64, deviceID, ip string, f db.GetFileRow, byTicket bool) {
	if s.kv != nil {
		key := fmt.Sprintf("%s%s:%s:%d", auditMergeKey, action, deviceID, f.ID)
		first, err := s.kv.SetNX(ctx, key, "1", auditMergeTTL)
		if err != nil {
			first = s.audited.first(key, s.now())
		}
		if !first {
			return
		}
	}
	detail := map[string]any{"device_id": deviceID, "file_id": f.ID, "name": f.Name, "purpose": f.Purpose, "ticket": byTicket}
	if f.ConvID.Valid {
		detail["conv_id"] = f.ConvID.Int64
	}
	if f.SpaceID.Valid {
		detail["space_id"] = f.SpaceID.Int64
	}
	what := "下载"
	if action == "file.preview" {
		what = "预览"
	}
	s.auditor.Record(ctx, auth.AuditEntry{Action: action, ActorID: userID, Target: "file:" + strconv.FormatInt(f.ID, 10), TargetLabel: f.Name,
		Summary: what + "“" + f.Name + "”", IP: ip, Detail: detail})
}
