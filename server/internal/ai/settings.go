package ai

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"im/server/internal/audit"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// AI 设置（docs/api/http/ai.md「设置与公网总开关」）。

// redactionRules 是发往公网前的脱敏规则，固定全部开启。
var redactionRules = []protocol.AIRedactionRule{
	{Kind: protocol.AIRedactPhone, Name: "手机号", Placeholder: "[手机号1]"}, {Kind: protocol.AIRedactIDCard, Name: "身份证号", Placeholder: "[身份证号1]"},
	{Kind: protocol.AIRedactBankCard, Name: "银行卡号", Placeholder: "[银行卡号1]"}, {Kind: protocol.AIRedactEmail, Name: "邮箱", Placeholder: "[邮箱1]"},
	{Kind: protocol.AIRedactIntranetIP, Name: "内网 IP", Placeholder: "[内网IP1]"},
}

// AdminSettings 是后台看到的全部设置。
func (s *Service) AdminSettings(ctx context.Context) (*protocol.AISettings, error) {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.Settings.AISettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	change, err := s.Settings.AIChange(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.publicSwitch(ctx, snap)
	if err != nil {
		return nil, err
	}
	v := &protocol.AISettings{DailyTokenLimit: st.DailyTokenLimit, OnOverload: st.OnOverload, ContextRounds: st.ContextRounds, ProxyURL: st.ProxyURL, Public: *pub, RedactionRules: redactionRules}
	if change != nil {
		v.UpdatedAt, v.UpdatedBy = &change.At, userRef(snap, change.By)
	}
	return v, nil
}

// publicSwitch 是公网总开关的当前状态。
func (s *Service) publicSwitch(ctx context.Context, snap *org.Snapshot) (*protocol.AIPublicSwitch, error) {
	pub, err := s.Settings.AIPublic(ctx, s.q)
	if err != nil {
		return nil, err
	}
	change, err := s.Settings.AIPublicChange(ctx)
	if err != nil {
		return nil, err
	}
	v := &protocol.AIPublicSwitch{Enabled: pub.Enabled, ApprovalNo: pub.ApprovalNo}
	if change != nil {
		v.ChangedAt, v.ChangedBy = &change.At, userRef(snap, change.By)
	}
	return v, nil
}

// SetSettings 整体替换设置，立即生效；清空出网代理时，原来经代理的提供方改为直连。
func (s *Service) SetSettings(ctx context.Context, who Actor, v protocol.AISettingsUpdateRequest) (*protocol.AISettings, error) {
	v.ProxyURL = strings.TrimSpace(v.ProxyURL)
	bad := map[string]string{}
	if v.DailyTokenLimit <= 0 {
		bad["daily_token_limit"] = "out_of_range"
	}
	if v.OnOverload != protocol.AIOverloadQueue && v.OnOverload != protocol.AIOverloadFallback {
		bad["on_overload"] = "invalid"
	}
	if !slices.Contains([]int{10, 20}, v.ContextRounds) {
		bad["context_rounds"] = "invalid"
	}
	if u, err := url.Parse(v.ProxyURL); v.ProxyURL != "" && (err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || strings.Trim(u.Path, "/") != "" ||
		u.RawQuery != "" || u.Fragment != "" || len(v.ProxyURL) > urlMax) { // 地址会显示在后台、写进操作日志，不能带口令
		bad["proxy_url"] = "invalid"
	}
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	}
	old, err := s.Settings.SetAI(ctx, who.UserID, v)
	if err != nil {
		return nil, err
	}
	if changes := audit.Changes(old, v); len(changes) > 0 {
		s.Auditor.Record(context.WithoutCancel(ctx), who.entry("ai.settings.update", "settings:ai", "AI 设置", "修改 AI 设置", map[string]any{"changes": changes}))
	}
	if v.ProxyURL == "" {
		if err := s.q.ClearAIProxy(ctx); err != nil { // 没清掉也不会经代理：没有代理地址时一律直连
			return nil, err
		}
	}
	return s.AdminSettings(ctx)
}

const (
	wordsMax = 1000
	wordMax  = 32 // 一个词最多这么多字
)

// SensitiveWords 是公网敏感词表。
func (s *Service) SensitiveWords(ctx context.Context) (*protocol.AISensitiveWords, error) {
	words, err := s.Settings.AIWords(ctx, s.q)
	if err != nil {
		return nil, err
	}
	v := &protocol.AISensitiveWords{Builtin: builtinWords, Custom: words.Custom}
	change, err := s.Settings.AIWordsChange(ctx)
	if err != nil || change == nil {
		return v, err
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	v.UpdatedAt, v.UpdatedBy = &change.At, userRef(snap, change.By)
	return v, nil
}

// SetSensitiveWords 整体替换补充的敏感词，立即生效。公网开着时不能清空整个词表。
func (s *Service) SetSensitiveWords(ctx context.Context, who Actor, custom []string) (*protocol.AISensitiveWords, error) {
	if len(custom) > wordsMax {
		return nil, invalidFields(map[string]string{"custom": "too_many"})
	}
	words := []string{}
	for _, w := range custom {
		switch w = strings.TrimSpace(w); {
		case foldWord(w) == "": // 只有零宽字符和空白的也是空的，留着就什么都命中
			return nil, invalidFields(map[string]string{"custom": "empty"})
		case utf8.RuneCountInString(w) > wordMax:
			return nil, invalidFields(map[string]string{"custom": "too_long"})
		case !slices.Contains(words, w):
			words = append(words, w)
		}
	}
	s.words.Lock()
	defer s.words.Unlock()
	if len(builtinWords)+len(words) == 0 {
		if pub, err := s.Settings.AIPublic(ctx, s.q); err != nil {
			return nil, err
		} else if pub.Enabled {
			return nil, invalidFields(map[string]string{"custom": "public_enabled"})
		}
	}
	old, err := s.Settings.SetAIWords(ctx, who.UserID, settings.AIWords{Custom: words})
	if err != nil {
		return nil, err
	}
	without := func(a, b []string) []string {
		return slices.DeleteFunc(slices.Clone(a), func(w string) bool { return slices.Contains(b, w) })
	}
	if added, removed := without(words, old.Custom), without(old.Custom, words); len(added)+len(removed) > 0 {
		s.Auditor.Record(context.WithoutCancel(ctx), who.entry("ai.sensitive_words.update", "settings:ai_words", "公网敏感词",
			fmt.Sprintf("修改公网敏感词：增加 %d 个，删除 %d 个", len(added), len(removed)), map[string]any{"added": added, "removed": removed}))
	}
	return s.SensitiveWords(ctx)
}
