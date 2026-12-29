package ai

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"im/server/internal/db"
	"im/server/internal/hanzi"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 选模型（docs/api/http/ai.md「路由与切换」）。

// catalog 是选模型要用的全部配置，一次取好。
type catalog struct {
	snap      *org.Snapshot
	settings  protocol.AISettingsUpdateRequest
	public    bool     // 公网总开关
	words     []string // 公网敏感词，换成小写和半角
	joined    []string // words 再去掉汉字之间的间隔
	in        taint    // 这次的内容里有什么
	providers map[int64]*provider
	routes    map[string]route
}

type provider struct {
	db.AiProvider
	facts
	down bool
}

func (p *provider) isPublic() bool { return p.facts.Kind == protocol.AIProviderPublic }

// candidate 是一个能用的候选，no 是它在全部候选里的位置。
type candidate struct {
	ref
	p        *provider
	no       int
	rerouted bool // 排在它前面的公网模型因为敏感词没有用
}

// used 是实际用的模型，界面按它标明来源。
func (c candidate) used() protocol.AIModelUsed {
	return protocol.AIModelUsed{Name: c.model, Provider: c.p.facts.Name, IsPublic: c.p.isPublic(), Fallback: c.no > 0, SensitiveRerouted: c.rerouted}
}

func (s *Service) catalog(ctx context.Context) (*catalog, error) {
	c := &catalog{providers: map[int64]*provider{}}
	var err error
	if c.snap, err = s.Org.Snapshot(ctx); err != nil {
		return nil, err
	}
	if c.settings, err = s.Settings.AISettings(ctx, s.q); err != nil {
		return nil, err
	}
	pub, err := s.Settings.AIPublic(ctx, s.q)
	if err != nil {
		return nil, err
	}
	c.public = pub.Enabled
	custom, err := s.Settings.AIWords(ctx, s.q)
	if err != nil {
		return nil, err
	}
	c.addWords(append(custom.Custom, builtinWords...)) // 总开关关着也取：这时做的摘要，开了以后还会用
	list, err := s.q.AIProviders(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		f, err := factsOf(&p)
		if err != nil {
			return nil, err
		}
		_, down := s.pool.health(p.ID)
		c.providers[p.ID] = &provider{p, f, down}
	}
	c.routes, err = loadRoutes(ctx, s.q)
	return c, err
}

// provider 返回模型的提供方；没有登记或模型不在列表里时返回 nil。
func (c *catalog) provider(r ref) *provider {
	if p := c.providers[r.provider]; p != nil && slices.Contains(p.facts.Models, r.model) {
		return p
	}
	return nil
}

// publicOpen 判断公网模型在这项能力下是否对 uid 开放：总开关、能力、范围三项都满足。部门含下级。
func (c *catalog) publicOpen(uid int64, r route) bool {
	if !c.public || !r.allowPublic {
		return false
	}
	return r.scope == protocol.AIPublicScopeAll || slices.ContainsFunc(c.snap.DeptsOf(uid), func(id int64) bool { return slices.Contains(r.depts, id) })
}

// opened 报告公网模型在一项能力下有没有对谁开放，和是不是对全单位开放：选了根部门也算全单位。
func (c *catalog) opened(r route) (some, all bool) {
	if !c.public || !r.allowPublic || r.scope == protocol.AIPublicScopeAll {
		some = c.public && r.allowPublic
		return some, some
	}
	for _, id := range r.depts {
		if d, ok := c.snap.Dept(id); ok && c.snap.Live(id) {
			some, all = true, all || d.ParentID == 0
		}
	}
	return some, all
}

// kbOpen 报告知识库的内容能不能替 uid 发往公网。
func (c *catalog) kbOpen(uid int64) bool { return c.publicOpen(uid, c.routes[protocol.AIFeatureKB]) }

// barred 报告这次的内容能不能替 uid 发往公网，true 是不能。
func (c *catalog) barred(uid int64) bool { return c.in.hit || c.in.kb && !c.kbOpen(uid) }

// kbInside 报告 uid 的对话是不是可能用公网模型，而知识库没有对他开放公网：这时对话里不能带知识库的问答。
func (c *catalog) kbInside(uid int64, modelID string) bool {
	r := c.routes[protocol.AIFeatureChat]
	return c.publicOpen(uid, r) && !c.kbOpen(uid) &&
		slices.ContainsFunc([]ref{parseRef(modelID), r.primary, r.fallback}, func(m ref) bool { p := c.provider(m); return p != nil && p.isPublic() })
}

// offered 判断模型能不能让 uid 选：提供方启用，公网的还要对本人开放。
func (c *catalog) offered(uid int64, r route, m ref) *provider {
	if p := c.provider(m); p != nil && p.facts.Enabled && (!p.isPublic() || c.publicOpen(uid, r)) {
		return p
	}
	return nil
}

// options 是 uid 在一项能力下可选的模型，默认的排第一；这项能力用不了时为空。
func (c *catalog) options(uid int64, feature string) []protocol.AIModelOption {
	r, out := c.routes[feature], []protocol.AIModelOption{}
	add := func(m ref) {
		id := m.id()
		if p := c.offered(uid, r, m); p != nil && !slices.ContainsFunc(out, func(o protocol.AIModelOption) bool { return o.ModelID == id }) {
			out = append(out, protocol.AIModelOption{ModelID: id, Name: m.model, Provider: p.facts.Name, IsPublic: p.isPublic(), Default: len(out) == 0, Available: !p.down})
		}
	}
	if add(r.primary); len(out) == 0 {
		add(r.fallback)
	}
	if len(out) > 0 {
		for _, m := range r.selectable {
			add(m)
		}
	}
	return out
}

// candidates 按“所选 → 首选 → 备选”列出能用的模型；一个也没有时返回为什么。
// again 表示所选的模型已经确认过可选，这次是重新选：它的提供方在这中间停用、删除了，就改用后面的，不再报错。
func (c *catalog) candidates(uid int64, feature, modelID string, again bool) ([]candidate, error) {
	r := c.routes[feature]
	all := []ref{r.primary, r.fallback}
	if modelID != "" {
		p := c.providers[parseRef(modelID).provider]
		gone := again && (p == nil || !p.facts.Enabled)
		if !gone && !slices.ContainsFunc(c.options(uid, feature), func(o protocol.AIModelOption) bool { return o.ModelID == modelID }) {
			return nil, fail(http.StatusForbidden, protocol.CodeAIModelNotAllowed, "所选模型现在不能用，请重新选择模型", map[string]any{"model_id": modelID})
		}
		all = append([]ref{parseRef(modelID)}, all...)
	}
	var out []candidate
	reason, blocked := protocol.AIReasonNotConfigured, false
	for i, m := range all {
		p := c.provider(m)
		switch {
		case p == nil || slices.Contains(all[:i], m):
		case !p.facts.Enabled || p.down:
			reason = protocol.AIReasonProviderDown
		case p.isPublic() && (!c.publicOpen(uid, r) || c.in.kb && !c.kbOpen(uid)):
			if reason == protocol.AIReasonNotConfigured {
				reason = protocol.AIReasonNotAllowed
			}
		case p.isPublic() && c.in.hit:
			blocked = true
		default:
			out = append(out, candidate{m, p, i, blocked})
		}
	}
	if len(out) == 0 && blocked {
		return nil, fail(http.StatusBadRequest, protocol.CodeAISensitiveBlocked, "该内容包含敏感信息，不能交给公网模型处理", nil)
	} else if len(out) == 0 {
		return nil, unavailable(reason)
	}
	return out, nil
}

// builtinWords 是随系统发布的公网敏感词，由保密部门提供；还没有提供，先空着。
var builtinWords = []string{}

func (c *catalog) addWords(words []string) {
	for _, w := range words {
		if w = foldWord(w); w != "" { // 以前存进去的可能只有零宽字符和空白
			c.words = append(c.words, w)
			c.joined = append(c.joined, tight(w))
		}
	}
}

// foldWord 把词和内容换成便于比较的样子，两头的空白去掉，部首编码的字换成正常汉字；narrow 里分开的横线和破折号、句号和点在这里算一样。
func foldWord(s string) string {
	plain, _ := narrow(hanzi.Unradical(s))
	return strings.TrimSpace(strings.NewReplacer("\x01", "-", "。", ".").Replace(strings.ToLower(string(plain))))
}

// 公文里的密级、标题常写成“机 密”，抽出来的正文和提示词里换行又会加上竖线。
const (
	gaps   = " \t\r\n|-·•・‧_*" // foldWord 以后的写法
	gapMax = 4
)

// tight 去掉两个汉字之间连续不超过 gapMax 个的 gaps，内容是 foldWord 换过的。逗号、顿号、句号隔开的不去；不在两个汉字之间的不动。
// 群消息的材料里每个换行后面都加了竖线和空格（marks），先去掉，不算进间隔。
func tight(s string) string {
	in := []rune(strings.ReplaceAll(s, "\n| ", "\n"))
	out := make([]rune, 0, len(in))
	for i := 0; i < len(in); i++ {
		out = append(out, in[i])
		if !unicode.Is(unicode.Han, in[i]) {
			continue
		}
		j := i + 1
		for j < len(in) && j-i <= gapMax && strings.ContainsRune(gaps, in[j]) {
			j++
		}
		if j < len(in) && unicode.Is(unicode.Han, in[j]) {
			i = j - 1
		}
	}
	return string(out)
}

// hit 报告内容有没有命中敏感词：不分大小写、全角半角，不管中间夹没夹零宽字符、汉字之间有没有间隔，含有就算。
func (c *catalog) hit(s string) bool {
	if len(c.words) == 0 {
		return false
	}
	s = foldWord(s)
	if slices.ContainsFunc(c.words, func(w string) bool { return strings.Contains(s, w) }) {
		return true
	}
	s = tight(s)
	return slices.ContainsFunc(c.joined, func(w string) bool { return strings.Contains(s, w) })
}

// wordsKey 认得出词表有没有改过。
func (c *catalog) wordsKey() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(c.words, "\n"))))
}

// taint 是 AI 写的一段内容是按什么写的，它自己不一定还有那个词。它自己有的、引用的片段里后来加进词表的也算。a 为空是人写的，不看。
func (c *catalog) taint(a *protocol.AIMessageMeta, text string) taint {
	return taint{kb: fromKB(a), hit: a != nil && (a.Sensitive || a.Model.SensitiveRerouted || c.hit(text) ||
		slices.ContainsFunc(a.Sources, func(x protocol.AISource) bool { return c.hit(x.FileName + "\n" + x.Snippet) }))}
}

// hitIn 看要发给模型的内容。系统的说明是固定的，不看，所以里面不能放用户写的内容，名字也不行。
func (c *catalog) hitIn(msgs []Message) bool {
	return slices.ContainsFunc(msgs, func(m Message) bool { return m.Role != "system" && c.hit(m.Content) })
}

func unavailable(reason string) *Error {
	return fail(http.StatusServiceUnavailable, protocol.CodeAIUnavailable, reasonMsg[reason], map[string]any{"reason": reason})
}

// Status 是 uid 能不能用 AI、各能力的状态和今天的额度。
func (s *Service) Status(ctx context.Context, uid int64) (*protocol.AIStatusResponse, error) {
	c, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	resp := &protocol.AIStatusResponse{AppID: protocol.AppIDAIAssistant, ContextRounds: c.settings.ContextRounds}
	if resp.Quota, err = s.quota(ctx, uid, c.settings.DailyTokenLimit); err != nil {
		return nil, err
	}
	spaces, err := s.Spaces.List(ctx, uid, protocol.SpaceListQuery{})
	if err != nil {
		return nil, fmt.Errorf("能检索的空间：%w", err)
	}
	resp.KBSpaceCount = len(spaces.Items)
	for _, f := range features {
		v := protocol.AIFeatureStatus{Feature: f}
		list, err := c.candidates(uid, f, "", false)
		switch e, _ := err.(*Error); { //nolint:errorlint // candidates 只返回 *Error
		case e != nil:
			v.Reason, _ = e.Body.Details["reason"].(string)
		case resp.Quota.Used >= resp.Quota.DailyLimit:
			v.Reason = protocol.AIReasonQuotaExceeded
		default:
			m := list[0].used()
			v.Available, v.Model = true, &m
			v.MayUsePublic = slices.ContainsFunc(c.routes[f].refs(), func(m ref) bool { p := c.offered(uid, c.routes[f], m); return p != nil && p.isPublic() })
		}
		v.Msg = reasonMsg[v.Reason]
		resp.Available = resp.Available || v.Available
		resp.Features = append(resp.Features, v)
	}
	if !resp.Available {
		// 各项的原因不一样时，先说自己会恢复的。
		for _, r := range []string{protocol.AIReasonQuotaExceeded, protocol.AIReasonProviderDown, protocol.AIReasonNotAllowed, protocol.AIReasonNotConfigured} {
			if slices.ContainsFunc(resp.Features, func(f protocol.AIFeatureStatus) bool { return f.Reason == r }) {
				resp.Reason, resp.Msg = r, reasonMsg[r]
				break
			}
		}
	}
	return resp, nil
}

// Models 是 uid 在各能力下可选的模型；feature 不为空时只取这一项。
func (s *Service) Models(ctx context.Context, uid int64, feature string) (*protocol.AIModelsResponse, error) {
	if feature != "" && !slices.Contains(features, feature) {
		return nil, invalidFields(map[string]string{"feature": "invalid"})
	}
	c, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	resp := &protocol.AIModelsResponse{Items: []protocol.AIFeatureModels{}}
	for _, f := range features {
		if feature == "" || feature == f {
			resp.Items = append(resp.Items, protocol.AIFeatureModels{Feature: f, Models: c.options(uid, f)})
		}
	}
	return resp, nil
}
