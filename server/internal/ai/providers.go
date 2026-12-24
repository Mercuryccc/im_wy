package ai

import (
	"context"
	"encoding/json"
	"fmt"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 模型提供方的登记（docs/api/http/ai.md「模型提供方」）。

// facts 是提供方里能改的设置，不含密钥。
type facts struct {
	Name           string   `json:"name"`
	Kind           string   `json:"kind"`
	BaseURL        string   `json:"base_url"`
	Models         []string `json:"models"`
	MaxConcurrency int      `json:"max_concurrency"`
	TimeoutS       int      `json:"timeout_s"`
	UseProxy       bool     `json:"use_proxy"`
	Enabled        bool     `json:"enabled"`
}

func factsOf(p *db.AiProvider) (facts, error) {
	v := facts{p.Name, p.Kind, p.BaseUrl, nil, int(p.MaxConcurrency), int(p.TimeoutS), p.UseProxy, p.Enabled}
	if err := json.Unmarshal(p.Models, &v.Models); err != nil {
		return v, fmt.Errorf("提供方 %d 的模型：%w", p.ID, err)
	}
	return v, nil
}

// status 是提供方现在的状态，public 是公网总开关。
func status(p *db.AiProvider, public bool) string {
	switch {
	case !p.Enabled:
		return protocol.AIProviderStatusDisabled
	case p.Kind == protocol.AIProviderPublic && !public:
		return protocol.AIProviderStatusPublicOff
	}
	return protocol.AIProviderStatusOK
}

func providerView(p *db.AiProvider, pub settings.AIPublic, snap *org.Snapshot) (*protocol.AIProvider, error) {
	f, err := factsOf(p)
	if err != nil {
		return nil, err
	}
	v := &protocol.AIProvider{ID: p.ID, Name: f.Name, Kind: f.Kind, BaseURL: f.BaseURL, APIKeySet: len(p.ApiKeyEnc) > 0, Models: f.Models, MaxConcurrency: f.MaxConcurrency,
		TimeoutS: f.TimeoutS, UseProxy: f.UseProxy, Enabled: f.Enabled, Status: status(p, pub.Enabled), UpdatedAt: p.UpdatedAt, UpdatedBy: userRef(snap, p.UpdatedBy)}
	if v.APIKeySet {
		v.APIKeyMasked = "••••" + p.ApiKeyLast4
	}
	return v, nil
}

// Providers 列出全部提供方，按建立的先后。
func (s *Service) Providers(ctx context.Context) (*protocol.AIProviderListResponse, error) {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	pub, err := s.Settings.AIPublic(ctx, s.q)
	if err != nil {
		return nil, err
	}
	list, err := s.q.AIProviders(ctx)
	if err != nil {
		return nil, err
	}
	resp := &protocol.AIProviderListResponse{Items: make([]protocol.AIProvider, len(list))}
	for i := range list {
		v, err := providerView(&list[i], pub, snap)
		if err != nil {
			return nil, err
		}
		resp.Items[i] = *v
	}
	return resp, nil
}
