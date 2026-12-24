package notice

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"im/server/internal/file"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 发布范围的上限（notices.md「谁能发布、能发给谁」）。
const (
	maxDepts = 100
	maxUsers = 500
)

// publisher 是能发布公告的人和他能发布的范围。
type publisher struct {
	id    int64
	snap  *org.Snapshot
	all   bool    // 系统管理员：全员、任意部门和人员；同时是部门管理员的也按系统管理员
	depts []int64 // 部门管理员被任命的部门，先任命的在前；不含已删除的部门
}

// publisher 返回 userID 的发布身份；不能发布公告时为 forbidden。
func (s *Service) publisher(ctx context.Context, userID int64) (*publisher, error) {
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	p := &publisher{id: userID, snap: snap}
	if p.all, err = s.q.IsSysadmin(ctx, userID); err != nil || p.all {
		return p, err
	}
	depts, err := s.q.AdminDepts(ctx, userID)
	if err != nil {
		return nil, err
	}
	p.depts = slices.DeleteFunc(depts, func(id int64) bool { return !snap.Live(id) })
	if len(p.depts) == 0 {
		return nil, fail(http.StatusForbidden, protocol.CodeForbidden, "只有系统管理员和部门管理员可以发布公告", nil)
	}
	return p, nil
}

// CanPublish 报告 userID 能不能发布公告。
func (s *Service) CanPublish(ctx context.Context, userID int64) (bool, error) {
	_, err := s.publisher(ctx, userID)
	if e := (*file.Error)(nil); errors.As(err, &e) {
		return false, nil
	}
	return err == nil, err
}

// manages 报告部门在管理范围内：被任命的部门和它们的下级部门。
func (p *publisher) manages(deptID int64) bool {
	return p.all || meet(p.snap.Ancestors(deptID), p.depts)
}

// managesUser 报告这个人的某个所属部门在管理范围内。
func (p *publisher) managesUser(userID int64) bool {
	return p.all || meet(p.snap.DeptsOf(userID), p.depts)
}

// meet 报告 a、b 有共同的 ID。
func meet(a, b []int64) bool {
	return slices.ContainsFunc(a, func(id int64) bool { return slices.Contains(b, id) })
}

// defaultDept 是默认的发布部门：系统管理员取主部门，部门管理员取第一个被任命的部门；没有时为 0。
func (p *publisher) defaultDept() int64 {
	if !p.all {
		return p.depts[0]
	}
	return primaryDept(p.snap, p.id)
}

// primaryDept 返回这个人的主部门；没有主部门、主部门已删除时为 0。
func primaryDept(snap *org.Snapshot, userID int64) int64 {
	if u, ok := snap.User(userID); ok {
		for _, m := range u.Depts {
			if m.Primary && snap.Live(m.DeptID) {
				return m.DeptID
			}
		}
	}
	return 0
}

// unique 去掉重复的 ID，保留原来的顺序。
func unique(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	var out []int64
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// normScope 检查范围的格式，不对的写进 fields；返回去掉重复的范围，和类型不对应的部分丢掉。
func normScope(sc protocol.NoticeScope, fields map[string]string) protocol.NoticeScope {
	out := protocol.NoticeScope{Kind: sc.Kind}
	count := func(field string, n, most int) {
		switch {
		case n == 0:
			fields[field] = "required"
		case n > most:
			fields[field] = "too_many"
		}
	}
	switch sc.Kind {
	case protocol.NoticeScopeAll:
	case protocol.NoticeScopeDepts:
		out.DeptIDs = unique(sc.DeptIDs)
		count("scope.dept_ids", len(out.DeptIDs), maxDepts)
	case protocol.NoticeScopeUsers:
		out.UserIDs = unique(sc.UserIDs)
		count("scope.user_ids", len(out.UserIDs), maxUsers)
	case "":
		fields["scope.kind"] = "required"
	default:
		fields["scope.kind"] = "invalid"
	}
	return out
}

// allow 检查范围里的部门、人员和发布部门都存在（否则 not_found），都在能发布的范围内（否则 notice_scope_not_allowed，
// details 列出超出的）。没选范围时 sc 为 nil，没选发布部门时 publishDept 为 0。
func (p *publisher) allow(sc *protocol.NoticeScope, publishDept int64) error {
	var bad protocol.NoticeScopeNotAllowedDetails
	toAll := false
	if sc != nil {
		toAll = sc.Kind == protocol.NoticeScopeAll && !p.all
		for _, id := range sc.DeptIDs {
			if !p.snap.Live(id) {
				return errNotFound("发布范围里的部门不存在")
			}
			if !p.manages(id) {
				bad.DeptIDs = append(bad.DeptIDs, id)
			}
		}
		for _, id := range sc.UserIDs {
			if _, ok := p.snap.User(id); !ok {
				return errNotFound("发布范围里的人员不存在")
			}
			if !p.managesUser(id) {
				bad.UserIDs = append(bad.UserIDs, id)
			}
		}
	}
	if publishDept != 0 {
		if !p.snap.Live(publishDept) {
			return errNotFound("发布部门不存在")
		}
		if !p.manages(publishDept) && !slices.Contains(bad.DeptIDs, publishDept) {
			bad.DeptIDs = append(bad.DeptIDs, publishDept)
		}
	}
	details := map[string]any{}
	if len(bad.DeptIDs) > 0 {
		details["dept_ids"] = bad.DeptIDs
	}
	if len(bad.UserIDs) > 0 {
		details["user_ids"] = bad.UserIDs
	}
	switch {
	case toAll:
		return fail(http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed, "只有系统管理员可以发给全员", details)
	case len(details) > 0:
		return fail(http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed,
			"只能发给你管理的部门和其中的人员，发布部门也只能选你管理的部门", details)
	}
	return nil
}

// expand 把范围展开成接收人：部门含下级，每人只算一次，按 ID。已停用的账号和系统内置管理员不算：
// 内置管理员是运维用的账号，不是单位里的人，通讯录里也没有它；被授予系统管理员角色的员工照常接收。
func expand(snap *org.Snapshot, sc protocol.NoticeScope) []int64 {
	return slices.DeleteFunc(snap.ActiveUsers(), func(id int64) bool {
		if u, _ := snap.User(id); u.Builtin {
			return true
		}
		switch sc.Kind {
		case protocol.NoticeScopeAll:
			return false
		case protocol.NoticeScopeDepts:
			return !meet(snap.DeptsOf(id), sc.DeptIDs)
		}
		return !slices.Contains(sc.UserIDs, id)
	})
}

// ComposeOptions 是发布页可选的范围和发布部门（notices.md「GET /api/v1/notices/compose-options」）。
func (s *Service) ComposeOptions(ctx context.Context, userID int64) (*protocol.NoticeComposeOptions, error) {
	p, err := s.publisher(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &protocol.NoticeComposeOptions{CanPublishAll: p.all, ScopeDepts: []protocol.DeptRef{}, PublishDepts: []protocol.DeptRef{},
		AllUserCount: len(expand(p.snap, protocol.NoticeScope{Kind: protocol.NoticeScopeAll}))}
	if id := p.defaultDept(); id != 0 {
		ref := deptRef(p.snap, id)
		out.DefaultPublishDept = &ref
	}
	if p.all {
		return out, nil
	}
	for _, id := range p.depts {
		out.ScopeDepts = append(out.ScopeDepts, deptRef(p.snap, id))
	}
	for _, id := range p.snap.LiveDepts() {
		if p.manages(id) {
			out.PublishDepts = append(out.PublishDepts, deptRef(p.snap, id))
		}
	}
	return out, nil
}

// ScopeCount 按发布的规则计算范围里的人数（notices.md「POST /api/v1/notices/scope-count」）。
func (s *Service) ScopeCount(ctx context.Context, userID int64, sc protocol.NoticeScope) (*protocol.NoticeScopeCountResponse, error) {
	p, err := s.publisher(ctx, userID)
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if sc = normScope(sc, fields); len(fields) > 0 {
		return nil, invalid(fields)
	}
	if err := p.allow(&sc, 0); err != nil {
		return nil, err
	}
	return &protocol.NoticeScopeCountResponse{RecipientCount: len(expand(p.snap, sc))}, nil
}

// scopeDetail 是带名称的发布范围，给发布人和起草人看。
func scopeDetail(snap *org.Snapshot, sc protocol.NoticeScope) *protocol.NoticeScopeDetail {
	out := &protocol.NoticeScopeDetail{Kind: sc.Kind}
	for _, id := range sc.DeptIDs {
		out.Depts = append(out.Depts, deptRef(snap, id))
	}
	for _, id := range sc.UserIDs {
		out.Users = append(out.Users, userRef(snap, id))
	}
	return out
}

func userRef(snap *org.Snapshot, id int64) protocol.UserRef {
	ref := protocol.UserRef{ID: id}
	if u, ok := snap.User(id); ok {
		ref.DisplayName = u.DisplayName
	}
	return ref
}

// deptRef 是部门的 ID 和名称，已删除的部门也有名称。
func deptRef(snap *org.Snapshot, id int64) protocol.DeptRef {
	ref := protocol.DeptRef{ID: id}
	if d, ok := snap.Dept(id); ok {
		ref.Name = d.Name
	}
	return ref
}

// CheckUpload 实现 file.Notices：能发布公告的人才能上传公告附件。
func (s *Service) CheckUpload(ctx context.Context, userID int64) error {
	_, err := s.publisher(ctx, userID)
	return err
}
