package admin

import (
	"cmp"
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// 后台的人员选择框（docs/api/http/admin.md「GET /api/v1/admin/user-search」）。

const (
	searchDefault = 20
	searchMax     = 50
	searchTextMax = 100 // 关键词最多多少字
)

// People 是人员索引，由 search.Index 实现。
type People interface {
	// People 按姓名、全拼、首字母、工号、部门名找人，按相关度排列；depts 不为 nil 时只找这些部门（含下级）里的人。
	People(ctx context.Context, q string, depts []int64, limit int) ([]int64, error)
}

func (h *Handler) searchUsers(c *gin.Context, a *Actor) (int, any, error) {
	var q protocol.AdminUserSearchRequest
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	text := strings.TrimSpace(q.Q)
	switch {
	case text == "":
		fields["q"] = "required"
	case utf8.RuneCountInString(text) > searchTextMax:
		fields["q"] = "too_long"
	}
	if q.Limit < 0 || q.Limit > searchMax {
		fields["limit"] = "out_of_range"
	}
	if len(fields) > 0 {
		return 0, nil, invalidFields(fields)
	}
	resp, err := h.svc.search(c.Request.Context(), a, text, cmp.Or(q.Limit, searchDefault))
	return http.StatusOK, resp, err
}

// search 用人员索引找人，资料和管理范围按 MySQL 里现在的为准。关键词不写日志。
func (s *Service) search(ctx context.Context, a *Actor, text string, limit int) (*protocol.AdminUserSearchResponse, error) {
	unavailable := fail(http.StatusServiceUnavailable, protocol.CodeUnavailable, "搜索服务暂不可用", nil)
	if s.people == nil {
		return nil, unavailable
	}
	var depts []int64
	if !a.sysadmin {
		depts = a.depts
	}
	ids, err := s.people.People(ctx, text, depts, limit)
	if err != nil {
		s.log.WarnContext(ctx, "查人员索引失败", "err", err)
		return nil, unavailable
	}
	all, err := people(ctx, s.q, a.snap, 0)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*person, len(all))
	for _, p := range all {
		byID[p.ID] = p
	}
	resp := &protocol.AdminUserSearchResponse{Items: []protocol.AdminUserSearchHit{}}
	for _, id := range ids {
		p := byID[id]
		if p == nil || !a.sees(p) {
			continue
		}
		hit := protocol.AdminUserSearchHit{User: p.ref(), Username: p.Username, Depts: []protocol.DeptRef{}, State: p.state(s.now())}
		for _, m := range p.depts {
			if d, ok := a.snap.Dept(m.DeptID); ok {
				hit.Depts = append(hit.Depts, protocol.DeptRef{ID: d.ID, Name: d.Name})
			}
		}
		resp.Items = append(resp.Items, hit)
	}
	return resp, nil
}
