package open

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func (e *env) sendTo(t *testing.T, token, reqID, to, kind, content string, want int, code string) protocol.OpenSendResponse {
	t.Helper()
	var got protocol.OpenSendResponse
	e.open(t, "POST", "/messages", token, fmt.Sprintf(`{"request_id":%q,"to":%s,"kind":%q,"content":%s}`, reqID, to, kind, content), want, code, &got)
	return got
}

const (
	toWang  = `{"type":"user","id":9}`
	toAlarm = `{"type":"group","id":1031}`
	hello   = `{"text":"夜间备份完成"}`
)

func TestSend(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, inspect)
	e.audits = nil
	first := e.sendTo(t, token, "r-1", toWang, "text", hello, 201, "")
	if first.Seq != 1 || first.Duplicate || !first.CreatedAt.Equal(t0) {
		t.Fatalf("第一条 = %+v", first)
	}
	if again := e.sendTo(t, token, "r-1", toAlarm, "card", `{}`, 200, ""); !again.Duplicate || again.MessageID != first.MessageID || again.Seq != 1 { // 不比较请求体
		t.Errorf("重发 = %+v", again)
	}
	second := e.sendTo(t, token, "r-2", toWang, "markdown", `{"title":"日报","text":"# 正常"}`, 201, "")
	if second.ConvID != first.ConvID || second.Seq != 2 {
		t.Errorf("第二条应在同一会话：%+v", second)
	}
	card := `{"title":"磁盘使用率","status":{"text":"严重","tone":"bad"},"fields":[{"label":"主机","value":"db-01"}],"buttons":[{"text":"查看","url":"https://a.local/1"}]}`
	third := e.sendTo(t, token, "r:3", toAlarm, "card", card, 201, "")
	e.sendTo(t, token, "r_4", toAlarm, "link", `{"title":"周报","desc":"第 3 周","url":"http://a.local/#w3"}`, 201, "")
	if third.ConvID != alarm {
		t.Errorf("发给群 = %+v", third)
	}
	var kind, sender, content, text string
	var senderID int64
	if err := e.conn.QueryRow("SELECT sender_kind, sender_id, kind, content, content_text FROM messages WHERE conv_id = ? AND seq = ?", third.ConvID, third.Seq).
		Scan(&sender, &senderID, &kind, &content, &text); err != nil || sender != "app" || senderID != 1001 || kind != "card" || text != "磁盘使用率" || !strings.Contains(content, "db-01") {
		t.Errorf("库里的消息 = %s %d %s %s %s %v", sender, senderID, kind, content, text, err)
	}
	var pushes int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM message_pushes").Scan(&pushes); err != nil || pushes != 4 {
		t.Errorf("待推送 %d 条 %v", pushes, err)
	}
	if want := []string{"1001:user:9", "1001:user:9", "1001:conv:1031", "1001:conv:1031"}; !slices.Equal(e.counted, want) { // 重发不计
		t.Errorf("计数 = %v", e.counted)
	}
	l := e.audits[len(e.audits)-2]
	if l.Action != "open.message.send" || l.Target != "conv:1031" || l.TargetLabel != "监控告警群" || l.Summary != "发消息给群 · 监控告警群" || l.Detail["event"] != "send_group" || l.Detail["msg_id"] != third.MessageID {
		t.Errorf("操作日志 = %+v", l)
	}
	if raw, _ := json.Marshal(e.audits); strings.Contains(string(raw), "备份完成") || strings.Contains(string(raw), "db-01") || strings.Contains(string(raw), "周报") {
		t.Errorf("操作日志里有消息内容：%s", raw)
	}
	var a protocol.OpenApp
	if e.call(t, "GET", "/1001", "", 200, &a); a.LastCalledAt == nil || !a.LastCalledAt.Equal(t0) {
		t.Errorf("最近调用 = %v", a.LastCalledAt)
	}
	e.now = t0.Add(9 * time.Second)
	e.sendTo(t, token, "r-5", toWang, "text", hello, 201, "")
	if e.call(t, "GET", "/1001", "", 200, &a); !a.LastCalledAt.Equal(t0) {
		t.Errorf("10 秒内不重复更新：%v", a.LastCalledAt)
	}
}

func TestSendRejected(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, inspect) // 可见范围是信息技术部，群是监控告警群
	for _, to := range []string{`{"type":"user","id":35}`, `{"type":"user","id":99}`, `{"type":"group","id":1032}`, `{"type":"group","id":1033}`} {
		e.sendTo(t, token, "x", to, "text", hello, 403, "receiver_not_allowed")
	}
	e.call(t, "PATCH", "/1001", `{"visible_scope":{"all":false,"dept_ids":[],"user_ids":[21]}}`, 200, nil)
	e.audits = nil
	e.sendTo(t, token, "x", toWang, "text", hello, 403, "receiver_not_allowed") // 改可见范围立即生效
	if l := e.audits[0]; l.Detail["result"] != "rejected" || l.Target != "user:9" || l.Summary != "发消息给个人 · 接收人不允许" {
		t.Errorf("操作日志 = %+v", l)
	}
	e.call(t, "PATCH", "/1001", `{"group_ids":[]}`, 200, nil)
	e.sendTo(t, token, "x", toAlarm, "text", hello, 403, "receiver_not_allowed")
	toLi := `{"type":"user","id":21}`
	for _, c := range []struct{ to, kind, content, field string }{
		{`{"type":"dept"}`, "text", `{"text":" "}`, "参数不对：content.text（required），to.id（required），to.type（invalid）"},
		{toLi, "text", `{"text":"` + strings.Repeat("长", 5001) + `"}`, "content.text（too_long）"},
		{toLi, "text", `{"text":"a","mention_all":true}`, "content.mentions（not_supported）"},
		{toLi, "text", `{"text":1}`, "content（invalid）"},
		{toLi, "text", `null`, "content（required）"},
		{toLi, "sticker", `{}`, "kind（invalid）"},
		{toLi, "markdown", `{"title":"` + strings.Repeat("长", 65) + `"}`, "content.text（required），content.title（too_long）"},
		{toLi, "link", `{"title":"a","url":"javascript:alert(1)","image":{}}`, "content.image.id（required），content.url（invalid）"},
		{toLi, "image", `{}`, "content.file.id（required）"},
		{toLi, "card", `{"title":"a","status":{"text":"超过八个字的状态文字","tone":"red"},"fields":[{"label":""}],"buttons":[{"text":"a","url":"/x"},{"text":"a","url":"/x"},{"text":"a","url":"/x"},{"text":"a","url":"/x"}]}`,
			"content.buttons（too_many），content.buttons.url（invalid），content.fields.label（required），content.status.text（too_long），content.status.tone（invalid）"},
	} {
		w := e.open(t, "POST", "/messages", token, fmt.Sprintf(`{"request_id":"x","to":%s,"kind":%q,"content":%s}`, c.to, c.kind, c.content), 400, "invalid_request", nil)
		if !strings.Contains(w.Body.String(), c.field) {
			t.Errorf("%s %s = %s，应有 %s", c.kind, c.content, w.Body, c.field)
		}
	}
	e.sendTo(t, token, "x", toLi, "file", `{"file":{"id":7}}`, 404, "not_found")
	e.sendTo(t, token, "有空格 ", toLi, "text", hello, 400, "invalid_request")
	e.open(t, "POST", "/messages", "at_x", "{}", 401, "unauthorized", nil)
	e.open(t, "POST", "/messages", "", "{}", 401, "unauthorized", nil)

	e.audits, e.busy = nil, "open.receiver"
	for range 3 {
		if w := e.open(t, "POST", "/messages", token, `{"request_id":"x","to":`+toLi+`,"kind":"text","content":`+hello+`}`, 429, "receiver_rate_limited", nil); w.Header().Get("Retry-After") != "30" {
			t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
		}
	}
	if len(e.audits) != 1 {
		t.Errorf("同一接收方反复超限应只记一条：%d 条", len(e.audits))
	}
	e.busy = ""
	if m := e.sendTo(t, token, "x", toLi, "text", hello, 201, ""); m.Duplicate { // 前面失败的都不算
		t.Error("失败的请求不占用幂等键")
	}

	e.call(t, "PATCH", "/1001", `{"scopes":["contact:read"]}`, 200, nil)
	e.sendTo(t, token, "y", toLi, "text", hello, 403, "scope_required")
	e.call(t, "POST", "/1001/disable", "", 200, nil)
	e.sendTo(t, token, "y", toLi, "text", hello, 403, "app_disabled")
}

// 同时来的相同请求只写一条；第一次没写成的，重试时接着用定好的 ID；Redis 不可用时照常发。
func TestSendOnce(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, inspect)
	var inner protocol.OpenSendResponse
	e.race = func() { inner = e.sendTo(t, token, "r", toWang, "text", hello, 201, "") } // 外面这个查过没有以后，里面这个先发完
	if outer := e.sendTo(t, token, "r", toWang, "text", hello, 200, ""); !outer.Duplicate || inner.Duplicate || outer.MessageID != inner.MessageID || outer.Seq != 1 {
		t.Errorf("同时发 = %+v 和 %+v", inner, outer)
	}
	const planned = "0193f2d0-1b2c-7a8e-9c4d-5e6f7a8b9c0d"
	e.kv["open:idem:1001:half"] = planned
	if m := e.sendTo(t, token, "half", toWang, "text", hello, 201, ""); m.MessageID != planned || m.Duplicate || m.Seq != 2 {
		t.Errorf("接着发 = %+v", m)
	}
	e.down = errors.New("连不上 Redis")
	if m := e.sendTo(t, token, "half", toWang, "text", hello, 201, ""); m.Seq != 3 {
		t.Errorf("Redis 不可用时 = %+v", m)
	}
}

func TestRecallMessage(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, inspect)
	m := e.sendTo(t, token, "a", toWang, "text", hello, 201, "")
	late := e.sendTo(t, token, "b", toAlarm, "text", hello, 201, "")
	e.audits, e.now = nil, t0.Add(2*time.Minute)
	var got, again protocol.OpenRecallResponse
	e.open(t, "POST", "/messages/"+m.MessageID+"/recall", token, "", 200, "", &got)
	if got.MessageID != m.MessageID || !got.RecalledAt.Equal(e.now) {
		t.Errorf("撤回 = %+v", got)
	}
	if l := e.audits[0]; l.Action != "open.message.recall" || l.Target != fmt.Sprintf("msg:%d:1", m.ConvID) || l.Detail["msg_id"] != m.MessageID {
		t.Errorf("操作日志 = %+v", l)
	}
	e.now = t0.Add(2*time.Minute + time.Millisecond)
	w := e.open(t, "POST", "/messages/"+late.MessageID+"/recall", token, "", 403, "recall_expired", nil)
	if !strings.Contains(w.Body.String(), " 2 分钟") {
		t.Errorf("超时 = %s", w.Body)
	}
	if e.open(t, "POST", "/messages/"+m.MessageID+"/recall", token, "", 200, "", &again); !again.RecalledAt.Equal(got.RecalledAt) { // 过了时限也返回原来的结果
		t.Errorf("再撤回 = %+v", again)
	}
	var recalled, events int
	if err := e.conn.QueryRow("SELECT COUNT(recalled_at), COUNT(IF(kind = 'system', 1, NULL)) FROM messages").Scan(&recalled, &events); err != nil || recalled != 1 || events != 1 {
		t.Errorf("撤回了 %d 条，%d 条系统事件 %v", recalled, events, err)
	}
	if dup := e.sendTo(t, token, "a", toWang, "text", hello, 200, ""); dup.MessageID != m.MessageID {
		t.Errorf("撤回后用同一个幂等键 = %+v", dup)
	}

	_, other := e.register(t, `{"name":"别的","scopes":["msg:send"],"visible_scope":{"all":true},"ip_allowlist":["10.10.2.15"]}`)
	for _, id := range []string{m.MessageID, "0193f2d0-1b2c-7a8e-9c4d-5e6f7a8b9c0d", "x"} {
		e.open(t, "POST", "/messages/"+id+"/recall", other, "", 404, "not_found", nil)
		e.open(t, "PUT", "/cards/"+id, other, `{"card":{"title":"a"}}`, 404, "not_found", nil)
	}
}

func TestCardUpdate(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, inspect)
	m := e.sendTo(t, token, "a", toAlarm, "card", `{"title":"磁盘使用率超过 90%"}`, 201, "")
	text := e.sendTo(t, token, "b", toAlarm, "text", hello, 201, "")
	e.audits, e.now = nil, t0.Add(72*time.Hour) // 不限时间
	token = e.tokenOf(t, 1001)
	fixed := `{"card":{"title":"磁盘使用率","status":{"text":"已恢复","tone":"ok"}}}`
	var got protocol.OpenCardUpdateResponse
	if e.open(t, "PUT", "/cards/"+m.MessageID, token, fixed, 200, "", &got); got.MessageID != m.MessageID || !got.UpdatedAt.Equal(e.now) {
		t.Errorf("更新 = %+v", got)
	}
	want := protocol.OpenCardUpdatedEvent{Kind: "card_updated", ConvID: alarm, MsgID: m.MessageID, Seq: 1, UpdatedAt: e.now,
		Content: protocol.CardContent{Title: "磁盘使用率", Status: &protocol.CardStatus{Text: "已恢复", Tone: "ok"}}}
	if !reflect.DeepEqual(e.pushed, []any{[]int64{wang, li}, "event.push", want}) {
		t.Errorf("推送 = %+v", e.pushed)
	}
	if l := e.audits[0]; l.Action != "open.card.update" || l.Target != "msg:1031:1" {
		t.Errorf("操作日志 = %+v", l)
	}
	e.open(t, "PUT", "/cards/"+m.MessageID, token, `{"card":{}}`, 400, "invalid_request", nil)
	e.open(t, "PUT", "/cards/"+text.MessageID, token, fixed, 400, "invalid_request", nil)
	e.exec(t, "UPDATE messages SET recalled_at = ?, recalled_by = 9, recalled_by_kind = 'user' WHERE conv_id = 1031 AND seq = 1", e.now)
	e.open(t, "PUT", "/cards/"+m.MessageID, token, fixed, 409, "message_recalled", nil)
}

// tokenOf 直接给应用加一个现在有效的令牌。
func (e *env) tokenOf(t *testing.T, appID int64) string {
	t.Helper()
	token := fmt.Sprintf("oat_%d_%d", appID, e.now.Unix())
	e.exec(t, "INSERT INTO app_tokens (token_hash, app_id, expires_at) VALUES (?, ?, ?)", tokenHash(token), appID, e.now.Add(tokenTTL))
	return token
}
