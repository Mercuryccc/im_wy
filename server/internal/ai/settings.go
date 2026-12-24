package ai

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"im/server/internal/audit"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

const urlMax = 2048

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
