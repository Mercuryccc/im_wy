package open

import (
	"context"
	"database/sql"
	"time"

	"im/server/internal/audit"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 系统管理员看全部群的机器人、停用和恢复（docs/api/http/apps.md「系统管理员：群机器人」），以及给普通用户的机器人信息。

const (
	robotPage    = 50
	robotPageMax = 200
)

// AdminRobots 返回全部群的机器人，新添加的在前；已删除的和已解散的群里的不返回。
func (s *Service) AdminRobots(ctx context.Context, q protocol.RobotAdminListQuery) (*protocol.RobotAdminListResponse, error) {
	fields := map[string]string{}
	if q.Status != "" && q.Status != protocol.RobotStatusActive && q.Status != protocol.RobotStatusDisabled {
		fields["status"] = "invalid"
	}
	if q.Limit == 0 {
		q.Limit = robotPage
	}
	if q.Limit < 0 || q.Limit > robotPageMax {
		fields["limit"] = "out_of_range"
	}
	_, before, ok := audit.ParseCursor(q.Cursor)
	if !ok {
		fields["cursor"] = "invalid"
	}
	if len(fields) > 0 {
		return nil, invalidFields(fields)
	}
	rows, err := s.q.AdminRobots(ctx, db.AdminRobotsParams{BeforeID: before, ConvID: q.ConvID, Status: q.Status, Limit: int32(q.Limit) + 1}) //nolint:gosec // 不超过 robotPageMax
	if err != nil {
		return nil, err
	}
	resp := &protocol.RobotAdminListResponse{}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
		resp.NextCursor = audit.Cursor(rows[q.Limit-1].CreatedAt, rows[q.Limit-1].ID)
	}
	same, ids := make([]db.ListRobotsRow, len(rows)), make([]int64, len(rows))
	for i, r := range rows {
		same[i], ids[i] = db.ListRobotsRow(r), r.ConvID
	}
	list, err := s.toRobots(ctx, same)
	if err != nil {
		return nil, err
	}
	groups, err := s.groups(ctx, ids)
	if err != nil {
		return nil, err
	}
	today := day(s.Now())
	resp.Items = make([]protocol.RobotAdminItem, len(rows))
	for i, r := range rows {
		resp.Items[i] = protocol.RobotAdminItem{Robot: list[i], Conv: protocol.OpenGroupRef{ID: r.ConvID, Name: groups[r.ConvID].name}}
		if r.PushedDay == today {
			resp.Items[i].TodayCount = int(r.PushedCount)
		}
	}
	return resp, nil
}

// day 是 t 那一天，按服务器所在时区；写成 UTC 零点，和库里读出的 DATE 一样。
func day(t time.Time) sql.NullTime {
	y, m, d := t.Local().Date()
	return nullTime(time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
}

// AdminEnableRobot 由系统管理员停用或恢复机器人；群里自己停用的再由系统管理员停用时，群里就不能自己启用了。
func (s *Service) AdminEnableRobot(ctx context.Context, who Actor, id int64, on bool) (*protocol.Robot, error) {
	list, err := s.robots(ctx, 0, id)
	if err != nil {
		return nil, err
	}
	if id <= 0 || len(list) == 0 {
		return nil, errNoRobot
	}
	convID := list[0].ConvID
	var r protocol.Robot
	var log *entry
	var conv string
	err = s.lockGroup(ctx, convID, func(t *Service) error {
		groups, err := t.groups(ctx, []int64{convID})
		if err != nil {
			return err
		}
		if !groups[convID].live {
			return errNoRobot
		}
		conv = groups[convID].name
		r, log, err = t.applyRobot(ctx, convID, id, func(r protocol.Robot) (*entry, error) {
			done := r.DisabledByAdmin
			if on {
				done = r.Status == protocol.RobotStatusActive
			}
			if done {
				return nil, nil
			}
			return t.setRobotEnabled(ctx, id, on, true)
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	if log != nil {
		s.recordRobot(ctx, who, protocol.AuthRoleSysadmin, *log, r, conv)
	}
	return &r, nil
}

// RobotNames 返回机器人的名称，含已删除的；没有的不返回。
func (s *Service) RobotNames(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.q.RobotNames(ctx, ids)
	for _, r := range rows {
		out[r.ID] = r.Name
	}
	return out, err
}

// RobotProfiles 返回 ids 里 userID 所在（或曾经在）的群里的机器人，含已删除的，按 ids 的顺序。
func (s *Service) RobotProfiles(ctx context.Context, userID int64, ids []int64) ([]protocol.RobotProfile, error) {
	list := []protocol.RobotProfile{}
	if len(ids) == 0 {
		return list, nil
	}
	found := map[int64]protocol.RobotProfile{}
	rows, err := s.q.RobotProfiles(ctx, db.RobotProfilesParams{UserID: userID, Ids: ids})
	for _, r := range rows {
		p := protocol.RobotProfile{ID: r.ID, ConvID: r.ConvID, Name: r.Name, Desc: r.Description, Format: r.Format, Status: protocol.RobotStatusActive}
		if r.DisabledAt.Valid {
			p.Status = protocol.RobotStatusDisabled
		}
		if r.DeletedAt.Valid {
			p.Status = protocol.RobotStatusDeleted
		}
		found[r.ID] = p
	}
	for _, id := range ids { // 按传入的顺序
		if p, ok := found[id]; ok {
			list = append(list, p)
		}
	}
	return list, err
}
