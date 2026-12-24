package open

import (
	"cmp"
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 应用的调用记录（docs/api/http/apps.md「GET /api/v1/admin/apps/calls」）：从操作日志里读，不另建表。
// sso. 开头的由统一认证写（internal/sso）。

const (
	actionSSOLogin = "sso.login"
	actionNotice   = "sso.logout_notify"
	noticeTarget   = "sso_notice:" // 退出通知的 target，后面是任务 ID
)

// callActions 是算作调用记录的动作。
var callActions = []string{"open.token.issue", "open.message.send", "open.message.recall", "open.card.update", "open.contact.read", "open.contact.resolve",
	"open.file.upload", actionSSOLogin, actionNotice}

// Calls 查调用记录，从新到旧。写一条 open.call.query（翻页见 audit.NewView）。
func (s *Service) Calls(ctx context.Context, a Actor, q protocol.OpenCallsQuery) (*protocol.OpenCallsResponse, error) {
	page, bad, err := audit.AppRecords(ctx, s.q, s.Now(), audit.AppQuery{Actions: callActions, From: q.From, To: q.To, AppID: q.AppID, Result: q.Result, Limit: q.Limit, Cursor: q.Cursor})
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	} else if err != nil {
		return nil, err
	}
	names, err := s.Names(ctx, page.AppIDs)
	if err != nil {
		return nil, err
	}
	dead, err := s.deadNotices(ctx, page.Records)
	if err != nil {
		return nil, err
	}
	resp := &protocol.OpenCallsResponse{Items: []protocol.OpenCallRecord{}, NextCursor: page.Next, Total: page.Total, Failed: page.Failed}
	for _, r := range page.Records {
		resp.Items = append(resp.Items, callRecord(r, names, dead[r.Target].Status))
	}
	filter := q
	filter.Cursor, filter.Limit = "", 0
	if audit.NewView(ctx, s.KV, q.Cursor == "", a.UserID, "open.call.query", filter) {
		s.Auditor.Record(ctx, auth.AuditEntry{Action: "open.call.query", ActorID: a.UserID, Role: protocol.AuditActorSysadmin, IP: a.IP,
			Summary: fmt.Sprintf("查看应用调用记录，本页 %d 条", len(resp.Items)), Detail: audit.Details(q)})
	}
	return resp, nil
}

// deadNotices 返回没成功的退出通知最近的死信，按 target；还在自动重试的没有。
func (s *Service) deadNotices(ctx context.Context, list []audit.AppRecord) (map[string]db.DeadNoticesRow, error) {
	var ids [][]byte
	for _, r := range list {
		if r.Action == actionNotice && r.Detail.Result != protocol.OpenCallResultSuccess {
			id, _ := hex.DecodeString(strings.TrimPrefix(r.Target, noticeTarget))
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.q.DeadNotices(ctx, ids)
	out := make(map[string]db.DeadNoticesRow, len(rows))
	for _, r := range rows {
		out[noticeTarget+hex.EncodeToString(r.TaskID)] = r
	}
	return out, err
}

// callRecord 把一条操作日志换成调用记录；开放接口的 detail 由 recordCall 写。dead 是退出通知最近的死信的状态，没有时为空。
func callRecord(r audit.AppRecord, names map[int64]string, dead string) protocol.OpenCallRecord {
	d := r.Detail
	v := protocol.OpenCallRecord{ID: r.ID, At: r.At, App: protocol.OpenAppRef{ID: r.AppID, Name: cmp.Or(names[r.AppID], d.AppName)}, Event: d.Event, Summary: r.Summary,
		Result: d.Result, Attempts: 1, ErrorCode: d.ErrorCode, IP: r.Ip, RequestID: d.RequestID, HTTPStatus: d.HTTPStatus, LatencyMS: d.LatencyMS}
	if d.Result != protocol.OpenCallResultSuccess && strings.HasPrefix(r.Action, "sso.") {
		v.ErrorCode = d.Result
	}
	switch r.Action {
	case actionSSOLogin:
		v.Event = protocol.OpenCallEventSSOLogin
		switch d.Result {
		case protocol.OpenCallResultSuccess:
		case protocol.SSOResultWrongPassword, protocol.SSOResultAccountLocked:
			v.Result = protocol.OpenCallResultFailed
		default:
			v.Result = protocol.OpenCallResultRejected
		}
	case actionNotice:
		v.Event, v.Attempts = protocol.OpenCallEventSLONotify, d.Attempts
		switch {
		case d.Result == protocol.OpenCallResultSuccess:
		case dead == protocol.MonitorDeadRequeued || dead == "" && d.Result == protocol.SSOResultNotifyRetrying:
			v.Result = protocol.OpenCallResultRetrying
		default:
			v.Result, v.CanRetry = protocol.OpenCallResultFailed, dead == protocol.MonitorDeadPending
		}
	}
	return v
}

// SetRequeue 接上死信的重新投递：requeue 按死信的 ID 重投，已经处理过的返回 false。在开始提供服务之前调用。
func (s *Service) SetRequeue(requeue func(ctx context.Context, id, by int64) (bool, error)) {
	s.requeue = requeue
}

// RetryCall 立即重发失败的单点退出通知，就是把它的死信重新投递。
func (s *Service) RetryCall(ctx context.Context, a Actor, id int64) (*protocol.OpenCallRecord, error) {
	r, err := audit.AppRecordByID(ctx, s.q, callActions, id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "调用记录不存在", nil)
	}
	dead, err := s.deadNotices(ctx, []audit.AppRecord{*r})
	if err != nil {
		return nil, err
	}
	names, err := s.Names(ctx, []int64{r.AppID})
	if err != nil {
		return nil, err
	}
	v := callRecord(*r, names, dead[r.Target].Status)
	ok := v.CanRetry
	if ok {
		if ok, err = s.requeue(ctx, dead[r.Target].ID, a.UserID); err != nil {
			return nil, err
		}
	}
	if !ok {
		return nil, fail(http.StatusConflict, protocol.CodeConflict, "只有失败的单点退出通知可以立即重发", nil)
	}
	s.Auditor.Record(ctx, auth.AuditEntry{Action: "open.app.call_retry", ActorID: a.UserID, Role: protocol.AuditActorSysadmin, IP: a.IP, Target: fmt.Sprintf("app:%d", r.AppID), TargetLabel: v.App.Name,
		Summary: "立即重发" + r.Summary, Detail: map[string]any{"call_id": id}})
	v.Result, v.CanRetry = protocol.OpenCallResultRetrying, false
	return &v, nil
}
