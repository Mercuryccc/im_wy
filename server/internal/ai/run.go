package ai

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"im/server/internal/im"
	"im/server/internal/protocol"
)

const generateMax = 5 * time.Minute // 一次生成最多这么久，不含排队

// answerMax 是一次最多要这么多字：写成消息以后编码不超过 256 KB（messages.md「大小上限」），正常的回答到不了。
const answerMax = 30000

// errTooLong 是生成满了时限，errTooMuch 是写得太长：不算提供方的失败，也不换模型。
var (
	errTooLong = &callError{reason: "生成超过时限"}
	errTooMuch = &callError{reason: "回答超过字数上限"}
)

// Call 是一次生成。
type Call struct {
	UserID   int64
	Feature  string
	ModelID  string // 用户选的模型，没有选为空
	Text     string // 用户写的内容：里面有敏感词的，一开始就不去公网模型那里排队
	Messages []Message
	// Prompt 在轮到以后才按 p 拼内容，有它就不看 Messages。模型不接受、没有能用的内网模型时会再拼一次，少带一些。
	Prompt func(ctx context.Context, p *pick) ([]Message, error)
	Limit  time.Duration // 最多生成这么久，0 是 generateMax
	half   bool          // 还有备选时，等首个片段最多用掉一半的时限
	in     taint         // Messages 里带上的 AI 写的内容
	trail  *trail
}

// taint 是内容里有什么，决定能不能发往公网。
type taint struct {
	hit bool // 有敏感词，或是按有敏感词的内容写出来的
	kb  bool // 有知识库写的，或是带着知识库的内容写出来的
}

func (a taint) and(b taint) taint { return taint{a.hit || b.hit, a.kb || b.kb} }

// pick 决定一次带哪些内容。
type pick struct {
	c     *catalog
	uid   int64
	short bool  // 模型嫌上一次的太长：少带一些
	clean bool  // 没有能用的内网模型：不能发往公网的都不带
	in    taint // 带上了的里面有什么
}

// take 报告一条 AI 写的内容带不带，in 是它里面有什么。
func (p *pick) take(in taint) bool {
	if p.clean && (in.hit || in.kb && !p.c.kbOpen(p.uid)) {
		return false
	}
	p.in = p.in.and(in)
	return true
}

// lines 去掉 list 里不带的。
func (p *pick) lines(list []im.Line) []im.Line {
	return slices.DeleteFunc(list, func(l im.Line) bool { return !p.take(p.c.taint(l.AI, l.Text)) })
}

// trail 是一件事做到现在的情况；分几次生成的，后面几次接着用。
type trail struct {
	taint                         // 前面几次的内容里有的：结果是按它们写的，后面几次也算
	chosen bool                   // 用户选的模型已经确认过可选
	failed []ref                  // 白等了一阵、没有输出就失败了的，后面几次放到最后再试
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
	Queued func(pos int)                             // 排队的位置，1 表示下一个
	Start  func(used protocol.AIModelUsed, in taint) // 交给一个模型时调，in 是写到现在的内容里有什么；它没有输出就失败、换了一个时再调一次
	Text   func(text string)
}

// Check 在发起以前检查：有没有能用的模型，今天的额度用完没有，排队的人满了没有。text 是用户写的内容，命中敏感词时不能用公网模型。
func (s *Service) Check(ctx context.Context, uid int64, feature, modelID, text string) error {
	c, err := s.catalog(ctx)
	if err != nil {
		return err
	}
	c.in.hit = c.hit(text)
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
	clean := false        // 不带不能发往公网的
	call.trail = cmp.Or(call.trail, &trail{})
	tr := call.trail
	for again := tr.chosen; ; again = true {
		c, err := s.catalog(ctx)
		if err != nil {
			return err
		}
		c.see(call)
		list, err := c.candidates(call.UserID, call.Feature, call.ModelID, again)
		if list = slices.DeleteFunc(list, func(x candidate) bool { return slices.Contains(failed, x.ref) }); err == nil && len(list) == 0 {
			err = unavailable(protocol.AIReasonProviderDown)
		}
		if err != nil && !clean && call.Prompt != nil && call.in != (taint{}) && asError(err).Body.Code != protocol.CodeAIModelNotAllowed { // 带着它们只能用内网模型，又没有能用的
			clean, call.Messages, call.in = true, nil, taint{}
			continue
		} else if err != nil {
			return s.blocked(ctx, call.UserID, call.Feature, err)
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
			if err != nil || i < 0 { // 回到上面再看一次
				s.pool.release(x.provider)
				continue
			}
			x = list[i]
		}
		if call.Prompt != nil {
			p := &pick{c: c, uid: call.UserID, short: refused != nil, clean: clean}
			err := guard(func() (err error) { call.Messages, err = call.Prompt(ctx, p); return err })
			call.in = p.in
			if err == nil && slices.Equal(call.Messages, refused) {
				err = errRefused
			}
			if err != nil {
				s.pool.release(x.provider)
				return err
			}
		}
		if c.see(call); x.p.isPublic() && c.barred(call.UserID) { // 轮到才拼好的内容里有
			s.pool.release(x.provider)
			continue
		}
		once := call
		once.half = call.half && slices.ContainsFunc(list, func(y candidate) bool {
			return y.ref != x.ref && !slices.Contains(failed, y.ref) && !slices.Contains(tr.failed, y.ref) && (!y.p.isPublic() || !c.barred(call.UserID))
		})
		begin := time.Now()
		started, err := s.generate(ctx, c, x, once, out)
		spent := time.Since(begin)
		tr.spent += spent
		call.Limit = max(cmp.Or(call.Limit, s.longest)-spent, 1) // 换模型以前用掉的也算
		if err == nil {
			tr.used, tr.taint = append(tr.used, x.used()), c.in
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
		case e == errTooMuch: //nolint:errorlint // 同上
			return interrupted("回答太长，已经中断，请分几次问")
		case started:
			return interrupted("生成中断，请重试")
		case !e.next && call.Prompt != nil && refused == nil:
			refused = call.Messages
			continue
		case !e.next:
			return errRefused
		}
		if failed = append(failed, x.ref); spent >= s.longest/60 { // 马上返回的错误不费时间，下一次仍先试它
			tr.failed = append(tr.failed, x.ref)
		}
	}
}

// see 记下 call 的内容里有什么。
func (c *catalog) see(call Call) {
	c.in = call.trail.and(call.in)
	c.in.hit = c.in.hit || c.hit(call.Text) || c.hitIn(call.Messages)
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
		to.early = limit / 2
	}
	left := answerMax
	if err == nil {
		out.Start(call.trail.mark(x.used()), c.in)
		err = s.ask(run, to, call.Messages, &row, func(text string) {
			if text == "" || left < 0 {
				return
			}
			started = true
			if left -= utf8.RuneCountInString(text); left < 0 {
				text = clip(text, left+utf8.RuneCountInString(text))
				cancel()
			}
			out.Text(text)
		})
		if to.public && row.id == 0 { // 没有发出去
			return false, err
		}
	}
	switch {
	case ctx.Err() != nil && err != nil:
		row.status, err = usageStopped, ctx.Err()
	case err == nil && left >= 0:
	default:
		if left < 0 {
			err = errTooMuch
		} else if run.Err() != nil {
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
