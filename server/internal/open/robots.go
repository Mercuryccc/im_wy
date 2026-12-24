package open

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 群机器人的全局设置和查看（docs/api/http/apps.md「系统管理员：群机器人」「群主和群管理员：群机器人」）。

const robotsMax = 10 // 每个群

// RobotSettings 返回群机器人的全局设置，带上部门的名称。
func (s *Service) RobotSettings(ctx context.Context) (*protocol.RobotSettings, error) {
	v, err := s.Settings.RobotSettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	v.Depts = make([]protocol.DeptRef, len(v.DeptIDs))
	for i, id := range v.DeptIDs {
		v.Depts[i].ID = id
		if d, ok := snap.Dept(id); ok {
			v.Depts[i].Name = d.Name
		}
	}
	return &v, nil
}

// SetRobotSettings 整体替换群机器人的全局设置，立即生效。范围是所有群时不保存部门；已经选了的部门后来被删除，不妨碍改别的。
func (s *Service) SetRobotSettings(ctx context.Context, who Actor, req protocol.RobotSettings) (*protocol.RobotSettings, error) {
	old, err := s.Settings.RobotSettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	v := protocol.RobotSettings{Enabled: req.Enabled, Scope: req.Scope, DeptIDs: []int64{}}
	switch req.Scope {
	case protocol.RobotScopeAll:
	case protocol.RobotScopeDepts:
		v.DeptIDs = unique(req.DeptIDs)
		if len(v.DeptIDs) == 0 {
			return nil, invalidFields(map[string]string{"dept_ids": "required"})
		}
		if slices.ContainsFunc(v.DeptIDs, func(id int64) bool { return !snap.Live(id) && !slices.Contains(old.DeptIDs, id) }) {
			return nil, invalidFields(map[string]string{"dept_ids": "not_found"})
		}
	default:
		return nil, invalidFields(map[string]string{"scope": "invalid"})
	}
	if old, err = s.Settings.SetRobots(ctx, who.UserID, v); err != nil {
		return nil, err
	}
	if changes := audit.Changes(old, v); len(changes) > 0 {
		s.Auditor.Record(ctx, auth.AuditEntry{Action: "open.robot.settings_update", ActorID: who.UserID, Role: protocol.AuthRoleSysadmin, IP: who.IP,
			Target: "settings:robots", TargetLabel: "群机器人设置", Summary: "修改群机器人设置", Detail: map[string]any{"changes": changes}})
	}
	return s.RobotSettings(ctx)
}

// robotsBlocked 是 g 里的机器人不能添加和推送的原因；可用时为 nil。
func (s *Service) robotsBlocked(ctx context.Context, g group) (*Error, error) {
	v, err := s.Settings.RobotSettings(ctx, s.q)
	if err != nil {
		return nil, err
	}
	if !v.Enabled {
		return fail(http.StatusForbidden, protocol.CodeFeatureDisabled, "系统管理员已关闭群机器人", nil), nil
	}
	if v.Scope == protocol.RobotScopeAll {
		return nil, nil
	}
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	dept := g.dept // 普通群按群主的主部门
	if u, ok := snap.User(g.owner); dept == 0 && ok && len(u.Depts) > 0 {
		dept = u.Depts[0].DeptID
	}
	if slices.ContainsFunc(snap.Ancestors(dept), func(id int64) bool { return slices.Contains(v.DeptIDs, id) }) {
		return nil, nil
	}
	return fail(http.StatusForbidden, protocol.CodeRobotDeptNotAllowed, "本群所在部门不允许使用群机器人", nil), nil
}

// robotGroup 取群和当前用户在群里的角色；群不存在、已解散时返回 not_found，不在群里返回 not_member。
func (s *Service) robotGroup(ctx context.Context, convID, userID int64) (group, string, error) {
	list, err := s.groups(ctx, []int64{convID})
	if err != nil {
		return group{}, "", err
	}
	g, ok := list[convID]
	if !ok || !g.live {
		return g, "", fail(http.StatusNotFound, protocol.CodeNotFound, "群不存在或已解散", nil)
	}
	m, err := s.q.GetMember(ctx, db.GetMemberParams{ConvID: convID, UserID: userID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && m.Status != protocol.ConvStatusActive {
		return g, "", fail(http.StatusForbidden, protocol.CodeNotMember, "你不在这个群里", nil)
	}
	return g, m.Role, err
}

func canManage(role string) bool {
	return role == protocol.ConvRoleOwner || role == protocol.ConvRoleAdmin
}

// Robots 返回群里的机器人，群成员都能看；IP 白名单只给群主和群管理员。
func (s *Service) Robots(ctx context.Context, who Actor, convID int64) (*protocol.RobotListResponse, error) {
	g, role, err := s.robotGroup(ctx, convID, who.UserID)
	if err != nil {
		return nil, err
	}
	list, err := s.robots(ctx, convID, 0)
	if err != nil {
		return nil, err
	}
	resp := &protocol.RobotListResponse{Items: list, CanManage: canManage(role), MaxRobots: robotsMax}
	if !resp.CanManage {
		for i := range list {
			list[i].IPAllowlist = nil
		}
	}
	blocked, err := s.robotsBlocked(ctx, g)
	if blocked != nil {
		resp.BlockedReason = blocked.Body.Code
	}
	return resp, err
}

// robots 读没删除的机器人；convID、id 为 0 时不限。
func (s *Service) robots(ctx context.Context, convID, id int64) ([]protocol.Robot, error) {
	rows, err := s.q.ListRobots(ctx, db.ListRobotsParams{ConvID: convID, ID: id})
	if err != nil {
		return nil, err
	}
	return s.toRobots(ctx, rows)
}

func (s *Service) toRobots(ctx context.Context, rows []db.ListRobotsRow) ([]protocol.Robot, error) {
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	list := make([]protocol.Robot, len(rows))
	for i, r := range rows {
		ips := []string{}
		if err := json.Unmarshal(r.IpAllowlist, &ips); err != nil {
			return nil, fmt.Errorf("机器人 %d 的 IP 白名单：%w", r.ID, err)
		}
		list[i] = protocol.Robot{ID: r.ID, ConvID: r.ConvID, Name: r.Name, Desc: r.Description, Format: r.Format, SignEnabled: r.SignEnabled, IPAllowlist: &ips,
			Status: protocol.RobotStatusActive, DisabledByAdmin: r.DisabledByAdmin, CreatedBy: userRef(snap, r.CreatedBy), CreatedAt: r.CreatedAt,
			LastPushedAt: timePtr(r.LastPushedAt)}
		if r.DisabledAt.Valid {
			list[i].Status = protocol.RobotStatusDisabled
		}
	}
	return list, nil
}
