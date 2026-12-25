package ai

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"im/server/internal/protocol"
)

const generateMax = 5 * time.Minute // 一次生成最多这么久，不含排队

// errTooLong 是生成满了时限：不算提供方的失败，也不换模型。
var errTooLong = &callError{reason: "生成超过时限"}

// Call 是一次生成。
type Call struct {
	UserID   int64
	Feature  string
	ModelID  string // 用户选的模型，没有选为空
	Text     string // 用户写的内容：里面有敏感词的，一开始就不去公网模型那里排队
	Messages []Message
	// Prompt 在轮到以后才拼内容，有它就不看 Messages。模型不接受时再用 short 拼一次，少带一些。
	Prompt func(ctx context.Context, short bool) ([]Message, error)
	Limit  time.Duration // 最多生成这么久，0 是 generateMax
	half   bool          // 等首个片段最多用掉一半的时限，给备选留出时间
	withKB bool          // 内容里有知识库的问答
	trail  *trail
}

// trail 是一件事做到现在的情况；分几次生成的，后面几次接着用。
type trail struct {
	hit    bool                   // 内容里有敏感词，或是按有敏感词的内容写出来的：从这以后都不用公网模型
	chosen bool                   // 用户选的模型已经确认过可选
	failed []ref                  // 没有输出就失败了的，后面几次放到最后再试
	spent  time.Duration          // 生成一共用掉的时间，不含排队
	used   []protocol.AIModelUsed // 生成了内容的模型
}

// mark 是用 used 接着生成时给用户看的来源：有一次用过公网的就标那个公网模型，有一次没用上首选就算备选。
func (t *trail) mark(used protocol.AIModelUsed) protocol.AIModelUsed {
	for _, u := range t.used {
		fallback, rerouted := used.Fallback || u.Fallback, used.SensitiveRerouted || u.SensitiveRerouted
		if u.IsPublic && !used.IsPublic {
			used = u
		}
		used.Fallback, used.SensitiveRerouted = fallback, rerouted && !used.IsPublic
	}
	return used
}

// Sink 接收生成的进展，几个函数依次调用。
type Sink struct {
	Queued func(pos int)                   // 排队的位置，1 表示下一个
	Start  func(used protocol.AIModelUsed) // 交给一个模型时调；它没有输出就失败、换了一个时再调一次
	Text   func(text string)
}

// Check 在发起以前检查：有没有能用的模型，今天的额度用完没有，排队的人满了没有。text 是用户写的内容，命中敏感词时不能用公网模型。
func (s *Service) Check(ctx context.Context, uid int64, feature, modelID, text string) error {
	c, err := s.catalog(ctx)
	if err != nil {
		return err
	}
	c.sensitive = c.hit(text)
	list, err := c.candidates(uid, feature, modelID, false)
	if err != nil {
		return s.blocked(ctx, uid, feature, err)
	}
	if err := s.checkQuota(ctx, uid, c.settings.DailyTokenLimit, feature); err != nil {
		return err
	}
	if !slices.ContainsFunc(list, func(x candidate) bool { return s.pool.room(x.provider, x.p.facts.MaxConcurrency) }) {
		return queueFull()
	}
	return nil
}

// blocked 在内容命中敏感词被拒绝时记一条调用记录，不记命中的词和内容；原样返回 err。
func (s *Service) blocked(ctx context.Context, uid int64, feature string, err error) error {
	if e := asError(err); e != nil && e.Body.Code == protocol.CodeAISensitiveBlocked {
		s.record(ctx, usage{uid: uid, feature: feature, status: usageBlocked})
	}
	return err
}

func queueFull() *Error {
	return fail(http.StatusServiceUnavailable, protocol.CodeAIQueueFull, "现在用 AI 的人太多，请稍后再试", map[string]any{"retry_after": 30})
}

// Run 选模型、排队并生成，全部输出交给 out 以后返回。ctx 取消（用户停止）时返回 ctx 的错误；已经输出过文字的失败也返回错误，不再换模型。
// 额度由调用方在发起以前用 Check 检查：已经开始的不中途截断。
func (s *Service) Run(ctx context.Context, call Call, out Sink) error {
	var failed []ref
	var refused []Message // 模型没有接受的内容
	call.trail = cmp.Or(call.trail, &trail{})
	tr := call.trail
	for again := tr.chosen; ; again = true {
		c, err := s.catalog(ctx)
		if err != nil {
			return err
		}
		c.see(call)
		list, err := c.candidates(call.UserID, call.Feature, call.ModelID, again)
		if err != nil {
			return s.blocked(ctx, call.UserID, call.Feature, err)
		}
		if list = slices.DeleteFunc(list, func(x candidate) bool { return slices.Contains(failed, x.ref) }); len(list) == 0 {
			return unavailable(protocol.AIReasonProviderDown)
		}
		tr.chosen = true
		slices.SortStableFunc(list, func(a, b candidate) int { return tr.order(a) - tr.order(b) })
		waited := false
		x, err := s.seat(ctx, c, list, func(pos int) { waited = true; out.Queued(pos) })
		if errors.Is(err, errGone) {
			continue
		} else if err != nil {
			return err
		}
		if waited { // 排队时设置可能改了：公网关了、换了地址或密钥
			if c, err = s.catalog(ctx); err == nil {
				c.see(call)
				list, err = c.candidates(call.UserID, call.Feature, call.ModelID, true)
			}
			i := slices.IndexFunc(list, func(y candidate) bool { return y.ref == x.ref })
			if err != nil || i < 0 {
				s.pool.release(x.provider)
				if err != nil {
					return s.blocked(ctx, call.UserID, call.Feature, err)
				}
				continue
			}
			x = list[i]
		}
		if call.Prompt != nil {
			err := guard(func() (err error) { call.Messages, err = call.Prompt(ctx, refused != nil); return err })
			if err == nil && slices.Equal(call.Messages, refused) {
				err = errRefused
			}
			if err != nil {
				s.pool.release(x.provider)
				return err
			}
		}
		if tr.hit = tr.hit || c.hitIn(call.Messages); tr.hit && x.p.isPublic() { // 轮到才拼好的内容里有
			s.pool.release(x.provider)
			continue
		}
		begin := time.Now()
		started, err := s.generate(ctx, c, x, call, out)
		spent := time.Since(begin)
		tr.spent += spent
		call.Limit = max(cmp.Or(call.Limit, s.longest)-spent, 1) // 换模型以前用掉的也算
		if err == nil {
			tr.used = append(tr.used, x.used())
			return nil
		}
		var e *callError
		switch {
		case errors.Is(err, errPublicOff): // 还没有发出去，重新选
			continue
		case !errors.As(err, &e):
			return err
		case e == errTooLong: //nolint:errorlint // 就是上面这一个
			return interrupted("生成时间太长，已经中断，请重试")
		case started:
			return interrupted("生成中断，请重试")
		case !e.next && call.Prompt != nil && refused == nil:
			refused = call.Messages
			continue
		case !e.next:
			return errRefused
		}
		failed, tr.failed = append(failed, x.ref), append(tr.failed, x.ref)
	}
}

// see 记下 call 的内容能不能给公网模型。
func (c *catalog) see(call Call) {
	c.sensitive, c.withKB = call.trail.hit || c.hit(call.Text) || c.hitIn(call.Messages), call.withKB
}

func (t *trail) order(x candidate) int {
	if slices.Contains(t.failed, x.ref) {
		return 1
	}
	return 0
}

var errRefused = interrupted("模型没有接受这次请求，内容可能太长了")

func interrupted(msg string) *Error {
	return fail(http.StatusServiceUnavailable, protocol.CodeAIUnavailable, msg, map[string]any{"reason": protocol.AIReasonProviderDown})
}

// seat 在候选里占一个位置，要排队时等到轮到为止。默认在第一个候选排队；设置成 fallback 时先找有空位的。
func (s *Service) seat(ctx context.Context, c *catalog, list []candidate, queued func(int)) (candidate, error) {
	if c.settings.OnOverload == protocol.AIOverloadFallback {
		for _, x := range list {
			if s.pool.take(x.provider, x.p.facts.MaxConcurrency) {
				return x, nil
			}
		}
	}
	for _, x := range list {
		if err := s.pool.wait(ctx, x.provider, x.p.facts.MaxConcurrency, queued); !errors.Is(err, errFull) {
			return x, err
		}
	}
	return candidate{}, queueFull()
}

// generate 用占好的位置调一次模型，完了让出位置、记下结果。started 表示已经输出过文字。
func (s *Service) generate(ctx context.Context, c *catalog, x candidate, call Call, out Sink) (started bool, err error) {
	defer s.pool.release(x.provider)
	limit := cmp.Or(call.Limit, s.longest)
	run, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	row := usage{uid: call.UserID, feature: call.Feature, model: x.ref, public: x.p.isPublic(), status: usageOK}
	to, err := s.endpoint(ctx, &x.p.AiProvider, x.model, c.settings.ProxyURL)
	if call.half {
		to.timeout = min(to.timeout, limit/2)
	}
	if err == nil {
		out.Start(call.trail.mark(x.used()))
		err = s.ask(run, to, call.Messages, &row, func(text string) {
			if text == "" {
				return
			}
			started = true
			out.Text(text)
		})
		if to.public && row.id == 0 { // 没有发出去
			return false, err
		}
	}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		row.status, err = usageStopped, ctx.Err()
	default:
		if run.Err() != nil {
			err = errTooLong
		}
		row.status = usageError
		s.Log.WarnContext(ctx, "调用模型没有成功", "provider_id", x.provider, "model", x.model, "feature", call.Feature, "started", started, "err", err)
	}
	s.pool.report(x.provider, err)
	if row.public && row.id == 0 { // 密钥解不开，什么都没有发往公网，不算一次请求
		return started, err
	}
	s.record(ctx, row)
	if row.tokens != (tokens{}) {
		note, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second) // 数据库卡住时不能一直占着位置
		defer cancel()
		if _, err := s.noteHit(note, call.UserID, c.settings.DailyTokenLimit, call.Feature); err != nil {
			s.Log.WarnContext(ctx, "没有查成今天的额度用完没有", "user_id", call.UserID, "err", err)
		}
	}
	return started, err
}
