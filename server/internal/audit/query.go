package audit

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	pageDefault = 50
	pageMax     = 200
	qMax        = 100
	qOnlyDays   = 30 // 只给 q 时查最近多少天：q 要逐行匹配
)

var (
	minTime = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

	actorRoles = []string{protocol.AuditActorSysadmin, protocol.AuditActorDeptAdmin, protocol.AuditActorUser,
		protocol.AuditActorApp, protocol.AuditActorSystem, protocol.AuditActorOps}
	actionChars = regexp.MustCompile(`^[a-z0-9_.]*$`)
)

// position 是上一页最后一条的位置，编码后作游标。
type position struct {
	At int64 `json:"at"` // 毫秒
	ID int64 `json:"id"`
}

// CheckQuery 检查各个筛选条件，返回不合法的参数和原因；接口桩也用它。
func CheckQuery(q protocol.AuditLogQuery) map[string]string {
	fields := map[string]string{}
	for name, bad := range map[string]bool{
		"actor_id":      q.ActorID < 0,
		"actor_role":    q.ActorRole != "" && !slices.Contains(actorRoles, q.ActorRole),
		"action":        !actionChars.MatchString(q.Action),
		"action_prefix": !actionChars.MatchString(q.ActionPrefix),
		"ip":            q.IP != "" && net.ParseIP(q.IP) == nil,
	} {
		if bad {
			fields[name] = "invalid"
		}
	}
	if utf8.RuneCountInString(strings.TrimSpace(q.Q)) > qMax {
		fields["q"] = "too_long"
	}
	return fields
}

// params 检查查询条件，换成 SQL 的参数。hasActor 表示请求里有 actor_id（0 也是条件：还没有账号的人）。
func params(q *protocol.AuditLogQuery, hasActor bool, now time.Time) (db.ListAuditLogsParams, error) {
	fields := CheckQuery(*q)
	p := db.ListAuditLogsParams{AllActors: !hasActor, ActorID: q.ActorID, ActorRole: q.ActorRole, Action: q.Action, Target: q.Target, Ip: q.IP, Q: strings.TrimSpace(q.Q),
		FromAt: minTime, ToAt: maxTime, CursorAt: maxTime, CursorID: math.MaxInt64}
	if q.ActionPrefix != "" {
		p.ActionLike = strings.ReplaceAll(q.ActionPrefix, "_", `\_`) + "%"
	}
	if ip := net.ParseIP(q.IP); ip != nil {
		p.Ip = ip.String()
	}
	if q.From != nil {
		p.FromAt = q.From.UTC()
	} else if p.Q != "" && !hasActor && q.ActorRole+q.Action+q.ActionPrefix+q.Target+q.IP == "" && q.To == nil {
		p.FromAt = now.AddDate(0, 0, -qOnlyDays)
	}
	if q.To != nil {
		p.ToAt = q.To.UTC()
	}
	if q.Cursor != "" {
		var at position
		raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		if err != nil || json.Unmarshal(raw, &at) != nil || at.ID < 1 {
			fields["cursor"] = "invalid"
		}
		p.CursorAt, p.CursorID = time.UnixMilli(at.At).UTC(), at.ID
	}
	if q.Limit == 0 {
		q.Limit = pageDefault
	}
	if q.Limit < 0 || q.Limit > pageMax {
		fields["limit"] = "out_of_range"
	}
	if len(fields) > 0 {
		return p, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
	}
	p.Limit = int32(q.Limit) + 1 //nolint:gosec // 不超过 pageMax
	return p, nil
}

// Logs 查询操作日志，从新到旧。写一条 audit.log.query（翻页见 NewView），在查询之后写，所以不出现在这次结果里。
func (s *Service) Logs(ctx context.Context, a Actor, q protocol.AuditLogQuery, hasActor bool) (*protocol.AuditLogListResponse, error) {
	p, err := params(&q, hasActor, s.clock())
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListAuditLogs(ctx, p)
	if err != nil {
		return nil, err
	}
	resp := &protocol.AuditLogListResponse{}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
		last := rows[q.Limit-1]
		raw, err := json.Marshal(position{At: last.At.UnixMilli(), ID: last.ID})
		if err != nil {
			return nil, err
		}
		resp.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	resp.Items = make([]protocol.AuditLogEntry, len(rows))
	for i, r := range rows {
		resp.Items[i] = protocol.AuditLogEntry{ID: r.ID, At: r.At, ActorRole: r.ActorRole, ActorID: r.ActorID, ActorName: actorName(r),
			Action: r.Action, ActionLabel: Label(r.Action), Target: r.Target, TargetLabel: r.TargetLabel, Summary: r.Summary,
			Detail: parseDetail(r.Detail), IP: r.Ip}
	}
	filter := q
	filter.Cursor, filter.Limit = "", 0
	if NewView(ctx, s.kv, q.Cursor == "", a.UserID, "audit.log.query", []any{hasActor, filter}) {
		detail := details(q)
		if hasActor {
			detail["actor_id"] = q.ActorID
		}
		s.auditor.Record(ctx, auth.AuditEntry{Action: "audit.log.query", ActorID: a.UserID, Role: protocol.AuditActorSysadmin, IP: a.IP,
			Summary: fmt.Sprintf("查询操作日志，本页 %d 条", len(rows)), Detail: detail})
	}
	return resp, nil
}

// actorName 是操作人的名字；没有账号时（工号不存在的登录、自助注册）为“未登录”。
func actorName(r db.ListAuditLogsRow) string {
	switch {
	case r.ActorRole == protocol.AuditActorSystem:
		return "系统"
	case r.ActorRole == protocol.AuditActorOps:
		return "运维（imctl）"
	case r.ActorID == 0:
		return "未登录"
	}
	return r.ActorName
}

// parseDetail 解开库里的 detail；被改得不是 JSON 对象时原样放在 raw 里，不让整页查不出来。
func parseDetail(raw string) map[string]any {
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	if dec.Decode(&out) != nil {
		return map[string]any{"raw": raw}
	}
	return out
}
