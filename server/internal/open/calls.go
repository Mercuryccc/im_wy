package open

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 应用的调用记录（docs/api/http/apps.md「GET /api/v1/admin/apps/calls」）：从操作日志里读，不另建表。
// 单点登录和单点退出通知由统一认证写，那边实现后再加进来。

const (
	callsRecent  = 24 * time.Hour      // 没给开始时间时查最近多久
	callsOldest  = 90 * 24 * time.Hour // 最早能查到多久以前
	callsDefault = 50
	callsMax     = 200
)

// callActions 是算作调用记录的动作。
var callActions = []string{"open.token.issue", "open.message.send", "open.message.recall", "open.card.update", "open.contact.read", "open.contact.resolve",
	"open.file.upload"}

// Calls 查调用记录，从新到旧。写一条 open.call.query（翻页见 audit.NewView）。
func (s *Service) Calls(ctx context.Context, a Actor, q protocol.OpenCallsQuery) (*protocol.OpenCallsResponse, error) {
	fields := map[string]string{}
	if q.AppID < 0 {
		fields["app_id"] = "invalid"
	}
	if q.Result != "" && q.Result != protocol.OpenCallResultSuccess && q.Result != protocol.OpenCallResultFailed {
		fields["result"] = "invalid"
	}
	if q.Limit == 0 {
		q.Limit = callsDefault
	}
	if q.Limit < 0 || q.Limit > callsMax {
		fields["limit"] = "out_of_range"
	}
	cursorAt, cursorID, ok := audit.ParseCursor(q.Cursor)
	if !ok {
		fields["cursor"] = "invalid"
	}
	if len(fields) > 0 {
		return nil, invalidFields(fields)
	}
	now := s.Now().UTC()
	to := now.Add(time.Second) // 刚写的也要查得到
	if q.To != nil {
		to = q.To.UTC()
	}
	from := to.Add(-callsRecent)
	if q.From != nil {
		from = q.From.UTC()
	}
	if oldest := now.Add(-callsOldest); from.Before(oldest) {
		from = oldest
	}
	sum, err := s.q.CountOpenCalls(ctx, db.CountOpenCallsParams{Actions: callActions, FromAt: from, ToAt: to, AppID: q.AppID, Result: q.Result})
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListOpenCalls(ctx, db.ListOpenCallsParams{Actions: callActions, FromAt: from, ToAt: to, AppID: q.AppID, Result: q.Result,
		CursorAt: cursorAt, CursorID: cursorID, Limit: int32(q.Limit) + 1}) //nolint:gosec // 不超过 callsMax
	if err != nil {
		return nil, err
	}
	resp := &protocol.OpenCallsResponse{Items: []protocol.OpenCallRecord{}, Total: int(sum.Total), Failed: int(sum.Failed)}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
		resp.NextCursor = audit.Cursor(rows[q.Limit-1].At, rows[q.Limit-1].ID)
	}
	for _, r := range rows {
		resp.Items = append(resp.Items, callRecord(r))
	}
	filter := q
	filter.Cursor, filter.Limit = "", 0
	if audit.NewView(ctx, s.KV, q.Cursor == "", a.UserID, "open.call.query", filter) {
		s.Auditor.Record(ctx, auth.AuditEntry{Action: "open.call.query", ActorID: a.UserID, Role: protocol.AuditActorSysadmin, IP: a.IP,
			Summary: fmt.Sprintf("查看应用调用记录，本页 %d 条", len(rows)), Detail: audit.Details(q)})
	}
	return resp, nil
}

// callRecord 把一条操作日志换成调用记录；detail 由 recordCall 写。
func callRecord(r db.ListOpenCallsRow) protocol.OpenCallRecord {
	var d struct {
		Event      string `json:"event"`
		Result     string `json:"result"`
		ErrorCode  string `json:"error_code"`
		RequestID  string `json:"request_id"`
		AppName    string `json:"app_name"`
		HTTPStatus int    `json:"http_status"`
		LatencyMS  int    `json:"latency_ms"`
	}
	_ = json.Unmarshal([]byte(r.Detail), &d) // 解不开时只有日志本身的几项，不让整页查不出来
	app := protocol.OpenAppRef{ID: r.ActorID, Name: r.AppName}
	if app.Name == "" {
		app.Name = d.AppName
	}
	return protocol.OpenCallRecord{ID: r.ID, At: r.At, App: app, Event: d.Event, Summary: r.Summary, Result: d.Result, Attempts: 1,
		ErrorCode: d.ErrorCode, IP: r.Ip, RequestID: d.RequestID, HTTPStatus: d.HTTPStatus, LatencyMS: d.LatencyMS}
}

// RetryCall 立即重发失败的单点退出通知。现在的记录都是开放接口调用，不能重发。
func (s *Service) RetryCall(ctx context.Context, id int64) (*protocol.OpenCallRecord, error) {
	_, err := s.q.OpenCallAction(ctx, db.OpenCallActionParams{ID: id, Actions: callActions})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "调用记录不存在", nil)
	} else if err != nil {
		return nil, err
	}
	return nil, fail(http.StatusConflict, protocol.CodeConflict, "只有失败的单点退出通知可以立即重发", nil)
}
