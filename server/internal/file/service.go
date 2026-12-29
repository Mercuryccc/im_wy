package file

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/kv"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// Limiter 是 Redis 令牌桶（kv.Limiter 实现）。
type Limiter interface {
	Allow(ctx context.Context, name, subject string, lim kv.Limit, now time.Time) (bool, time.Duration, error)
}

// Spaces 判断文件库的权限，由 space.Service 实现；它也要用文件模块，所以启动时用 SetSpaces 接上。
type Spaces interface {
	// CheckUpload 检查能不能把 size 字节的文件上传到空间的目录，不能时返回 *Error。
	CheckUpload(ctx context.Context, userID, spaceID, parentID, size int64) error
	// CanReadFile 报告能不能访问空间里的文件记录；own 是本人上传的。
	CanReadFile(ctx context.Context, userID, spaceID, fileID int64, own bool) (bool, error)
}

// Notices 判断公告的权限，由 notice.Service 实现；它也要用文件模块，所以启动时用 SetNotices 接上。
type Notices interface {
	// CheckUpload 检查能不能上传公告附件：要能发布公告，不能时返回 *Error。
	CheckUpload(ctx context.Context, userID int64) error
}

// Config 是 Service 的依赖；DB、Disk 必填。Limiter 不填时不限频；KV 不填时不能签发下载票据、操作日志不合并、不记 Office 转换用掉的时间；
// Auditor 不填时操作日志写进服务日志。
type Config struct {
	DB      *sql.DB
	Disk    *Disk
	Limiter Limiter
	KV      KV
	Auditor Auditor
	Pusher  Pusher // 推 stickers_changed；不设时不推
	// OnText 在 blob 的正文抽取有了结果时，在记下结果的事务里调用（服务端搜索据此更新索引）；found 为 false 是没有文字或
	// 抽不出来。可空。
	OnText func(ctx context.Context, q *db.Queries, blob BlobID, found bool) error
	// Office 把 Office 文件转成 PDF；不设时不转换，Office 文件不能预览。im-server 里只用来判断要不要排任务。
	Office Converter
	// Settings 是后台的消息与文件设置（文件策略）；不设时用默认值。
	Settings settings.Messages
	Now      func() time.Time
	Log      *slog.Logger
}

// Service 是文件模块的业务逻辑。
type Service struct {
	db      *sql.DB
	q       *db.Queries
	disk    *Disk
	limiter Limiter
	kv      KV
	audited auditedKeys
	auditor Auditor
	pusher  Pusher
	spaces  Spaces
	notices Notices
	onText  func(ctx context.Context, q *db.Queries, blob BlobID, found bool) error
	office  Converter
	// officeSlot 让快慢两条队列的 Office 转换一次只做一个，见 office.go。
	officeSlot chan struct{}
	// thumbSlot 让占内存多的图一次只解一张，见 thumb.go。
	thumbSlot chan struct{}
	now       func() time.Time

	settings settings.Messages

	pdfCmd     []string // 抽 PDF 正文的子进程，见 text.go
	pdfTimeout time.Duration
	thumbLimit time.Duration
	log        *slog.Logger
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{db: cfg.DB, q: db.New(cfg.DB), disk: cfg.Disk, limiter: cfg.Limiter, kv: cfg.KV, auditor: cfg.Auditor, pusher: cfg.Pusher,
		onText: cfg.OnText, office: cfg.Office, now: cfg.Now, log: cfg.Log, pdfCmd: defaultPDFCmd(), pdfTimeout: pdfTimeout, thumbLimit: thumbDecode,
		officeSlot: make(chan struct{}, 1), thumbSlot: make(chan struct{}, 1)}
	if s.settings = cfg.Settings; s.settings == nil {
		s.settings = settings.Static(settings.DefaultMessages())
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.auditor == nil {
		s.auditor = auth.LogAuditor{Log: s.log}
	}
	return s
}

// SetSpaces 接上文件库，启动时调用一次。没接上时文件库的文件一律当作不存在。
func (s *Service) SetSpaces(sp Spaces) { s.spaces = sp }

// SetNotices 接上公告，启动时调用一次。没接上时不能上传公告附件。
func (s *Service) SetNotices(n Notices) { s.notices = n }

// Policy 返回当前的文件策略，来自后台的“消息与文件设置”。
func (s *Service) Policy(ctx context.Context) (Policy, error) {
	st, err := s.settings.MessageSettings(ctx)
	if err != nil {
		return Policy{}, err
	}
	return Policy{MaxFileSize: st.MaxFileSize, TypeRule: st.TypeRule, Extensions: st.Extensions}, nil
}

// Error 是业务错误：HTTP 状态和错误体。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string { return "file: " + e.Body.Code }

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalidFields(fields map[string]string) *Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

func invalid(field, reason string) *Error { return invalidFields(map[string]string{field: reason}) }

func errUploadNotFound() *Error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "上传不存在", nil)
}

// rateLimit 从 subject 的桶里取一个令牌；超过时返回 429，details 带 retry_after（秒）和 reason。Redis 出错时放行。
func (s *Service) rateLimit(ctx context.Context, name, subject string, lim kv.Limit, reason string) error {
	if s.limiter == nil {
		return nil
	}
	ok, wait, err := s.limiter.Allow(ctx, name, subject, lim, s.now())
	if err != nil {
		s.log.WarnContext(ctx, "限频出错，放行", "name", name, "err", err)
		return nil
	}
	if ok {
		return nil
	}
	return fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "操作太频繁，请稍后再试",
		map[string]any{"retry_after": max(1, int(math.Ceil(wait.Seconds()))), "reason": reason})
}

// target 是上传的用途和目标。
type target struct {
	purpose                         string
	convID, spaceID, parentID, size int64
}

func targetOf(up db.UploadSession) target {
	return target{up.Purpose, up.ConvID.Int64, up.SpaceID.Int64, up.ParentID.Int64, up.Size}
}

// checkTarget 按用途检查本人能不能往目标里上传（files.md「用途」）：
//   - chat：本人是会话的成员；不在会话里为 not_found，退出、被移出为 not_member。
//   - space：对目标目录有写权限，剩余容量够（见 space.Service.CheckUpload）。
//   - notice：本人能发布公告。
//   - sticker 没有目标。
func (s *Service) checkTarget(ctx context.Context, userID int64, t target) error {
	switch t.purpose {
	case protocol.FilePurposeChat:
		m, err := s.q.GetMember(ctx, db.GetMemberParams{ConvID: t.convID, UserID: userID})
		if errors.Is(err, sql.ErrNoRows) {
			return fail(http.StatusNotFound, protocol.CodeNotFound, "会话不存在", nil)
		} else if err != nil {
			return err
		}
		if m.Status != protocol.ConvStatusActive {
			return fail(http.StatusForbidden, protocol.CodeNotMember, "你已不在这个会话里", nil)
		}
	case protocol.FilePurposeSpace:
		if s.spaces == nil {
			return fail(http.StatusNotFound, protocol.CodeNotFound, "空间不存在", nil)
		}
		return s.spaces.CheckUpload(ctx, userID, t.spaceID, t.parentID, t.size)
	case protocol.FilePurposeNotice:
		if s.notices == nil {
			return fail(http.StatusForbidden, protocol.CodeForbidden, "你没有发布公告的权限", nil)
		}
		return s.notices.CheckUpload(ctx, userID)
	}
	return nil
}

// checkFile 按文件策略和用途检查大小、类型。
func (s *Service) checkFile(ctx context.Context, purpose, name string, size int64) error {
	p, err := s.Policy(ctx)
	if err != nil {
		return err
	}
	ext := Ext(name)
	if purpose == protocol.FilePurposeSticker {
		p = Policy{MaxFileSize: min(p.MaxFileSize, protocol.StickerMaxBytes), TypeRule: protocol.FileTypeRuleWhitelist,
			Extensions: stickerExts}
	}
	if size > p.MaxFileSize {
		return fail(http.StatusRequestEntityTooLarge, protocol.CodeFileTooLarge, "文件太大了",
			map[string]any{"max_size": p.MaxFileSize})
	}
	if !p.Allows(ext) {
		return fail(http.StatusBadRequest, protocol.CodeFileTypeNotAllowed, "不允许上传这种类型的文件",
			map[string]any{"ext": ext, "type_rule": p.TypeRule})
	}
	return nil
}
