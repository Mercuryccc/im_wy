package open

import (
	"context"
	"encoding/json"
	"net/http"

	"im/server/internal/audit"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 群机器人的修改、停用启用、重置和删除（docs/api/http/apps.md「群主和群管理员：群机器人」）。

var errNoRobot = fail(http.StatusNotFound, protocol.CodeNotFound, "机器人不存在", nil)

// UpdateRobot 改机器人的设置，只改请求里出现的字段；什么都没变时不写操作日志。开启签名时返回新的签名密钥，关闭后旧的作废。
func (s *Service) UpdateRobot(ctx context.Context, who Actor, convID, id int64, req protocol.RobotUpdateRequest) (*protocol.RobotUpdateResponse, error) {
	resp := &protocol.RobotUpdateResponse{}
	r, err := s.changeRobot(ctx, who, convID, id, func(t *Service, g group, r protocol.Robot) (*entry, error) {
		old := protocol.RobotCreateRequest{Name: r.Name, Desc: r.Desc, Format: r.Format, SignEnabled: r.SignEnabled, IPAllowlist: *r.IPAllowlist}
		v := old
		set(&v.Name, req.Name)
		set(&v.Desc, req.Desc)
		set(&v.Format, req.Format)
		set(&v.SignEnabled, req.SignEnabled)
		set(&v.IPAllowlist, req.IPAllowlist)
		if err := checkRobot(&v); err != nil {
			return nil, err
		}
		if err := t.notBlocked(ctx, g); err != nil {
			return nil, err
		}
		after := r
		after.Name, after.Desc, after.Format, after.SignEnabled, after.IPAllowlist = v.Name, v.Desc, v.Format, v.SignEnabled, &v.IPAllowlist
		changes := audit.Changes(robotFacts(r, true), robotFacts(after, true))
		if len(changes) == 0 {
			return nil, nil
		}
		ips, err := json.Marshal(v.IPAllowlist)
		if err != nil {
			return nil, err
		}
		if err := t.q.UpdateRobot(ctx, db.UpdateRobotParams{Name: v.Name, Description: v.Desc, Format: v.Format, IpAllowlist: ips, UpdatedAt: s.now(), ID: id}); err != nil {
			return nil, err
		}
		switch {
		case v.SignEnabled && !old.SignEnabled:
			secret, err := t.newSign(ctx, id)
			if err != nil {
				return nil, err
			}
			resp.Credentials = &protocol.RobotCredentials{SignSecret: secret}
		case !v.SignEnabled && old.SignEnabled:
			if err := t.q.SetRobotSign(ctx, db.SetRobotSignParams{UpdatedAt: s.now(), ID: id}); err != nil {
				return nil, err
			}
		}
		return &entry{"open.robot.update", "修改", map[string]any{"changes": changes}}, nil
	})
	if err != nil {
		return nil, err
	}
	resp.Robot = *r
	return resp, nil
}

// EnableRobot 由群主、群管理员停用或启用机器人；系统管理员停用的不能在群里启用。已经是这个状态时什么也不做。
func (s *Service) EnableRobot(ctx context.Context, who Actor, convID, id int64, on bool) (*protocol.Robot, error) {
	return s.changeRobot(ctx, who, convID, id, func(t *Service, _ group, r protocol.Robot) (*entry, error) {
		if on && r.DisabledByAdmin {
			return nil, fail(http.StatusForbidden, protocol.CodeRobotDisabledByAdmin, "这个机器人由系统管理员停用，不能在群里启用", nil)
		}
		if on == (r.Status == protocol.RobotStatusActive) {
			return nil, nil
		}
		return t.setRobotEnabled(ctx, id, on, false)
	})
}

// setRobotEnabled 停用或启用机器人；byAdmin 表示停用的是系统管理员。
func (s *Service) setRobotEnabled(ctx context.Context, id int64, on, byAdmin bool) (*entry, error) {
	now := s.now()
	p, log := db.SetRobotDisabledParams{UpdatedAt: now, ID: id}, entry{"open.robot.enable", "启用", nil}
	if !on {
		p.DisabledAt, p.DisabledByAdmin = nullTime(now), byAdmin
		log = entry{"open.robot.disable", "停用", map[string]any{"by_admin": byAdmin}}
	}
	return &log, s.q.SetRobotDisabled(ctx, p)
}

// ResetRobotKey 换一个 Webhook 地址，旧的立即失效。
func (s *Service) ResetRobotKey(ctx context.Context, who Actor, convID, id int64, base string) (*protocol.RobotCredentials, error) {
	key := randomKey()
	_, err := s.changeRobot(ctx, who, convID, id, func(t *Service, _ group, _ protocol.Robot) (*entry, error) {
		return &entry{"open.robot.key_reset", "重置地址：", nil}, t.q.SetRobotKey(ctx, db.SetRobotKeyParams{KeyHash: keyHash(key), UpdatedAt: s.now(), ID: id})
	})
	return &protocol.RobotCredentials{WebhookURL: hookURL(base, key)}, err
}

// ResetRobotSign 换一个签名密钥，旧的立即失效；没开启签名时不能换。
func (s *Service) ResetRobotSign(ctx context.Context, who Actor, convID, id int64) (*protocol.RobotCredentials, error) {
	resp := &protocol.RobotCredentials{}
	_, err := s.changeRobot(ctx, who, convID, id, func(t *Service, _ group, r protocol.Robot) (_ *entry, err error) {
		if !r.SignEnabled {
			return nil, invalidFields(map[string]string{"sign_enabled": "not_enabled"})
		}
		resp.SignSecret, err = t.newSign(ctx, id)
		return &entry{"open.robot.sign_secret_reset", "重置签名密钥：", nil}, err
	})
	return resp, err
}

// DeleteRobot 删除机器人，地址立即失效；它发过的消息还在，名称照样查得到。
func (s *Service) DeleteRobot(ctx context.Context, who Actor, convID, id int64) error {
	_, err := s.changeRobot(ctx, who, convID, id, func(t *Service, _ group, r protocol.Robot) (*entry, error) {
		now := s.now()
		return &entry{"open.robot.delete", "删除", robotFacts(r, false)}, t.q.DeleteRobot(ctx, db.DeleteRobotParams{DeletedAt: nullTime(now), UpdatedAt: now, ID: id})
	})
	return err
}

// changeRobot 由群主、群管理员改群 convID 里的机器人 id：锁住群再执行 fn，提交后写 fn 返回的操作日志（没有改动时返回 nil）。
// 返回改过的机器人，删除时是原来的。
func (s *Service) changeRobot(ctx context.Context, who Actor, convID, id int64, fn func(t *Service, g group, r protocol.Robot) (*entry, error)) (*protocol.Robot, error) {
	var r protocol.Robot
	var log *entry
	var conv string
	err := s.inGroup(ctx, who, convID, func(t *Service, g group) (err error) {
		conv = g.name
		r, log, err = t.applyRobot(ctx, convID, id, func(r protocol.Robot) (*entry, error) { return fn(t, g, r) })
		return err
	})
	if err == nil && log != nil {
		s.recordRobot(ctx, who, protocol.AuditActorUser, *log, r, conv)
	}
	return &r, err
}

// applyRobot 在事务里取出群里的机器人、执行 fn，返回改过的。
func (s *Service) applyRobot(ctx context.Context, convID, id int64, fn func(r protocol.Robot) (*entry, error)) (r protocol.Robot, log *entry, err error) {
	list, err := s.robots(ctx, convID, id)
	if err != nil {
		return r, nil, err
	}
	if id <= 0 || len(list) == 0 {
		return r, nil, errNoRobot
	}
	if log, err = fn(list[0]); err != nil {
		return r, nil, err
	}
	now, err := s.robots(ctx, convID, id)
	if len(now) == 0 {
		now = list
	}
	return now[0], log, err
}
