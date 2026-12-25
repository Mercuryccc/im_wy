package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 发往公网模型的请求（docs/api/http/ai.md「公网：出网、脱敏、敏感词与留存」）。

// ask 把 msgs 发给 to，每收到一段就调 show，模型在思考时文字为空。用量和耗时记在 u 里。
// 发往公网的先脱敏、留存，回答里的占位符换回来再给 show；留存写不上就不发，这时 u.id 为 0，返回的不是 *callError。
// 公网关着、还没有连上就关闭的不发，返回 errPublicOff；连上以后关闭的立即断开。
func (s *Service) ask(ctx context.Context, to endpoint, msgs []Message, u *usage, show func(text string)) error {
	var back *restorer
	var said strings.Builder
	var connected atomic.Bool
	if to.public {
		var m *masker
		msgs, m = mask(msgs)
		back = &restorer{masker: m}
		var leave func()
		ctx, leave = s.outside.join(ctx)
		defer leave()
		pub, err := s.Settings.AIPublic(ctx, s.q) // 登记以后再看开关：在这以后关闭的都断得开
		if cutOff(ctx) || err == nil && !pub.Enabled {
			return errPublicOff
		} else if err != nil {
			return err
		}
		if err := s.keep(ctx, u, msgs); cutOff(ctx) {
			return errPublicOff
		} else if err != nil {
			return fmt.Errorf("留存发往公网的内容：%w", err)
		}
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	}
	begin := time.Now()
	var err error
	u.tokens, err = s.models.stream(ctx, to, msgs, func(text string) {
		if u.ttft == 0 {
			u.ttft = time.Since(begin)
		}
		if back != nil {
			said.WriteString(text)
			text = back.write(text)
		}
		show(text)
	})
	if u.answer = said.String(); back != nil && err == nil {
		show(back.rest())
	}
	u.latency = time.Since(begin)
	if err != nil && cutOff(ctx) {
		if !connected.Load() {
			return errPublicOff
		}
		return fail(http.StatusServiceUnavailable, protocol.CodeAIUnavailable, "公网大模型已关闭，生成中断。", map[string]any{"reason": protocol.AIReasonNotAllowed})
	}
	return err
}

var errPublicOff = errors.New("公网大模型已关闭")

// cutOff 报告 ctx 的公网请求是不是因为关闭总开关断开的。
func cutOff(ctx context.Context) bool { return errors.Is(context.Cause(ctx), errPublicOff) }

// outside 是进行中的公网请求。
type outside struct {
	mu   sync.Mutex
	seq  int
	live map[int]context.CancelCauseFunc
}

// join 登记一个请求，结束时调 leave。
func (o *outside) join(ctx context.Context) (_ context.Context, leave func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.live == nil {
		o.live = map[int]context.CancelCauseFunc{}
	}
	o.seq++
	id := o.seq
	o.live[id] = cancel
	return ctx, func() {
		o.mu.Lock()
		delete(o.live, id)
		o.mu.Unlock()
		cancel(nil)
	}
}

func (o *outside) cut() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, cancel := range o.live {
		cancel(errPublicOff)
	}
}

const approvalMax = 64

// EnablePublic 开启公网大模型的总开关；已经开启时不做任何事。
func (s *Service) EnablePublic(ctx context.Context, who Actor, req protocol.AIPublicEnableRequest) (*protocol.AIPublicSwitch, error) {
	no := strings.TrimSpace(req.ApprovalNo)
	if utf8.RuneCountInString(no) > approvalMax {
		return nil, invalidFields(map[string]string{"approval_no": "too_long"})
	}
	s.words.Lock()
	defer s.words.Unlock()
	custom, err := s.Settings.AIWords(ctx, s.q)
	if err != nil {
		return nil, err
	}
	missing := []string{}
	if foldWord(no) == "" { // 只有零宽字符和空白的也是没有填
		missing = append(missing, "approval_no")
	}
	if !req.Acknowledged {
		missing = append(missing, "acknowledged")
	}
	if len(builtinWords)+len(custom.Custom) == 0 {
		missing = append(missing, "sensitive_words")
	}
	if len(missing) > 0 {
		return nil, fail(http.StatusBadRequest, protocol.CodeAIPublicConfirmRequired, "开启公网大模型须填写批准文号、设好敏感词表并确认", map[string]any{"missing": missing})
	}
	return s.switchPublic(ctx, who, settings.AIPublic{Enabled: true, ApprovalNo: no}, "ai.public.enable", "开启公网大模型")
}

// DisablePublic 关闭总开关，进行中的公网请求立即断开。
func (s *Service) DisablePublic(ctx context.Context, who Actor) (*protocol.AIPublicSwitch, error) {
	return s.switchPublic(ctx, who, settings.AIPublic{}, "ai.public.disable", "关闭公网大模型")
}

func (s *Service) switchPublic(ctx context.Context, who Actor, v settings.AIPublic, action, summary string) (*protocol.AIPublicSwitch, error) {
	now, changed, err := s.Settings.SwitchAIPublic(ctx, who.UserID, v)
	if !v.Enabled {
		s.outside.cut() // 没有存上也先断开
	}
	if err != nil {
		return nil, err
	}
	if changed {
		s.Auditor.Record(context.WithoutCancel(ctx), who.entry(action, "settings:ai_public", "公网大模型", summary, map[string]any{"approval_no": now.ApprovalNo}))
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return s.publicSwitch(ctx, snap)
}

// keep 在发出以前写一条调用记录和要发的全部内容，中途停机时也留得下来；结束时 record 补上结果，补上以前算出错。
func (s *Service) keep(ctx context.Context, u *usage, msgs []Message) error {
	raw, err := json.Marshal(map[string]any{"model": u.model.model, "messages": msgs})
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q, now := s.q.WithTx(tx), s.now()
	first := *u
	first.status = usageError
	id, err := q.InsertAIUsage(ctx, first.row(now))
	if err != nil {
		return err
	}
	if err := q.InsertAIPublicLog(ctx, db.InsertAIPublicLogParams{UsageID: id, Request: raw, CreatedAt: now}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	u.id = id
	return nil
}

// kept 给 keep 写下的记录补上结果和回答全文。
func (s *Service) kept(ctx context.Context, u usage, now time.Time) error {
	r := u.row(now)
	if err := s.q.FinishAIUsage(ctx, db.FinishAIUsageParams{TokensIn: r.TokensIn, TokensOut: r.TokensOut, Status: r.Status, TtftMs: r.TtftMs, LatencyMs: r.LatencyMs, CreatedAt: now, ID: u.id}); err != nil {
		return err
	}
	return s.q.FinishAIPublicLog(ctx, db.FinishAIPublicLogParams{Response: u.answer, UsageID: u.id})
}
