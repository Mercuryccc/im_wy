package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"im/server/internal/db"
)

// 发往公网模型的请求（docs/api/http/ai.md「公网：出网、脱敏、敏感词与留存」）。

// ask 把 msgs 发给 to，每收到一段就调 show，模型在思考时文字为空。用量和耗时记在 u 里。
// 发往公网的先脱敏、留存，回答里的占位符换回来再给 show；留存写不上就不发，这时 u.id 为 0，返回的不是 *callError。
func (s *Service) ask(ctx context.Context, to endpoint, msgs []Message, u *usage, show func(text string)) error {
	var back *restorer
	var said strings.Builder
	if to.public {
		var m *masker
		msgs, m = mask(msgs)
		back = &restorer{masker: m}
		if err := s.keep(ctx, u, msgs); err != nil {
			return fmt.Errorf("留存发往公网的内容：%w", err)
		}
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
	return err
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
