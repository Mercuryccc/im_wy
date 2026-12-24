package open

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// robot 由群主添加一个机器人，返回它和地址里 /hooks 开始的部分。
func (e *env) robot(t *testing.T, body string) (protocol.RobotCreateResponse, string) {
	t.Helper()
	var made protocol.RobotCreateResponse
	e.as(t, wang, "POST", alarmRobots, body, 201, &made)
	return made, strings.TrimPrefix(made.Credentials.WebhookURL, "https://im.local")
}

// hook 推送一次，want 是状态码，code 是失败时的错误码。
func (e *env) hook(t *testing.T, path, body string, want int, code string) (*httptest.ResponseRecorder, protocol.RobotHookResponse) {
	t.Helper()
	w, r := httptest.NewRecorder(), httptest.NewRequest("POST", path, strings.NewReader(body))
	r.RemoteAddr = "10.10.2.15:4000"
	r.Header.Set("X-Forwarded-For", "192.0.2.1") // 不看这个
	e.h.ServeHTTP(w, r)
	var got protocol.RobotHookResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if ok := want == 200; w.Code != want || got.Code != code || ok != (got.ErrCode == 0 && got.ErrMsg == "ok" && got.MessageID != "") || !ok && got.ErrCode != want {
		t.Fatalf("%s = %d %s，应为 %d %s", body, w.Code, w.Body, want, code)
	}
	return w, got
}

// stored 是群里最后一条消息的类型和内容。
func (e *env) stored(t *testing.T) (id, kind, content string) {
	t.Helper()
	if err := e.conn.QueryRow("SELECT BIN_TO_UUID(id), kind, content FROM messages WHERE conv_id = ? AND sender_kind = 'robot' ORDER BY seq DESC LIMIT 1", alarm).Scan(&id, &kind, &content); err != nil {
		t.Fatal(err)
	}
	return id, kind, content
}

const pushText = `{"msgtype":"text","text":{"content":"磁盘满了"}}`

func TestHookFormats(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_at) VALUES (?, ?, 'member', 'active', ?)", alarm, chen, t0) // 已停用的人
	paths := map[string]string{}
	for _, f := range []string{"wecom", "dingtalk", "native"} {
		_, paths[f] = e.robot(t, fmt.Sprintf(`{"name":"%s","format":%q}`, f, f))
	}
	long := strings.Repeat("长", 5001)
	for _, x := range []struct{ format, body, kind, content string }{ // kind 为空时 content 是错误码
		{"wecom", `{"msgtype":"text","text":{"content":"备份失败","mentioned_list":["@all","IT0002","IT0035","nobody"],"mentioned_mobile_list":["@all","+86 138-0000-0009",""]}}`,
			"text", `{"text":"备份失败","mentions":[9,21]}`},
		{"wecom", `{"msgtype":"markdown","markdown":{"content":"\n### **[已恢复]** 磁盘\n> 主机：db-01"}}`, "markdown", `{"title":"[已恢复] 磁盘","text":"\n### **[已恢复]** 磁盘\n> 主机：db-01"}`},
		{"dingtalk", `{"msgtype":"text","text":{"content":"构建失败"},"at":{"atMobiles":["13800000009"],"atUserIds":["IT0009","IT0002"],"isAtAll":true}}`,
			"text", `{"text":"构建失败","mentions":[9,21]}`},
		{"dingtalk", `{"msgtype":"markdown","markdown":{"title":"构建失败","text":"#### 失败"},"at":{"atUserIds":["IT0002"]}}`, "markdown", `{"title":"构建失败","text":"#### 失败"}`},
		{"dingtalk", `{"msgtype":"markdown","markdown":{"title":" 构建\n失败 ","text":"a"}}`, "markdown", `{"title":"构建 失败","text":"a"}`},
		{"dingtalk", `{"msgtype":"markdown","markdown":{"title":"` + long[:65*3] + `","text":"a"}}`, "markdown", `{"title":"` + long[:64*3] + `","text":"a"}`},
		{"dingtalk", `{"msgtype":"markdown","markdown":{"text":"#### 失败"}}`, "markdown", `{"title":"失败","text":"#### 失败"}`},
		{"native", `{"kind":"text","content":{"text":"满了"},"mention_employee_nos":["IT0002"]}`, "text", `{"text":"满了","mentions":[21]}`},
		{"native", `{"kind":"link","content":{"title":"报告","url":"https://ci.example.local/1"}}`, "link", `{"title":"报告","url":"https://ci.example.local/1"}`},
		{"native", `{"kind":"card","content":{"title":"告警","status":{"text":"严重","tone":"bad"}}}`, "card", `{"title":"告警","status":{"text":"严重","tone":"bad"}}`},

		{"wecom", `{"kind":"text","content":{"text":"a"}}`, "", "robot_format_mismatch"}, {"native", pushText, "", "robot_format_mismatch"},
		{"wecom", `{"msgtype":"markdown","markdown":{"title":"a","text":"b"}}`, "", "robot_format_mismatch"},
		{"dingtalk", `{"msgtype":"markdown","markdown":{"content":"b"}}`, "", "robot_format_mismatch"},
		{"wecom", `{"msgtype":"news","news":{}}`, "", "robot_msgtype_unsupported"}, {"dingtalk", `{"msgtype":"actionCard"}`, "", "robot_msgtype_unsupported"},
		{"native", `{"kind":"image","content":{}}`, "", "robot_msgtype_unsupported"},
		{"wecom", `{"msgtype":"text"}`, "", "invalid_request"}, {"wecom", `{"msgtype":"markdown","markdown":{}}`, "", "invalid_request"}, {"wecom", `{}`, "", "invalid_request"},
		{"wecom", `磁盘`, "", "invalid_request"}, {"wecom", `{"msgtype":"text","text":{"content":" "}}`, "", "invalid_request"},
		{"dingtalk", `{"msgtype":"text","text":{"content":"` + long + `"}}`, "", "invalid_request"}, {"native", `{"content":{"text":"a"}}`, "", "invalid_request"},
		{"native", `{"kind":"markdown","content":{"text":"a"},"mention_mobiles":["1"]}`, "", "invalid_request"},
		{"native", `{"kind":"text","content":{"text":"a","mention_all":true}}`, "", "invalid_request"},
		{"native", `{"kind":"link","content":{"title":"a","url":"https://a.example/","image":{"id":1}}}`, "", "invalid_request"},
	} {
		if x.kind == "" {
			e.hook(t, paths[x.format], x.body, 400, x.content)
			continue
		}
		_, got := e.hook(t, paths[x.format], x.body, 200, "")
		var a, b any
		id, kind, content := e.stored(t)
		_, _ = json.Unmarshal([]byte(content), &a), json.Unmarshal([]byte(x.content), &b)
		if id != got.MessageID || kind != x.kind || fmt.Sprint(a) != fmt.Sprint(b) {
			t.Errorf("%s 存成 %s %s，应为 %s %s", x.body, kind, content, x.kind, x.content)
		}
	}
	e.hook(t, paths["wecom"], strings.Repeat("a", openBodyMax+1), 413, "payload_too_large")
	var seq int
	if err := e.conn.QueryRow("SELECT mention_seq FROM conversation_members WHERE conv_id = ? AND user_id = ?", alarm, li).Scan(&seq); err != nil || seq == 0 {
		t.Errorf("被 @ 的人没有记下来：%d %v", seq, err)
	}
	for _, l := range e.audits {
		if raw, _ := json.Marshal(l); strings.Contains(string(raw), "备份失败") || strings.Contains(string(raw), "db-01") {
			t.Errorf("操作日志里有消息内容：%s", raw)
		}
	}
}

func TestHookTitle(t *testing.T) {
	for text, want := range map[string]string{
		"\n### **[已恢复]** 磁盘\n> 主机": "[已恢复] 磁盘",
		"> ## 引用里的标题":              "引用里的标题",
		">没有空格":                    "没有空格",
		"#1024 号工单":                "#1024 号工单",
		"-5 度":                     "-5 度",
		"*重要* 通知":                  "重要 通知",
		"3*4 等于 12":                "3*4 等于 12",
		"```\nerror: timeout\n```": "error: timeout",
		"---\n* * *\n正文":           "正文",
		"- [查看 [1] 日志](https://ci.example.local/a) 完成": "查看 [1] 日志 完成",
		"<font color=\"warning\">12 个</font>~~错误~~`x`": "12 个错误x",
		"---":                   "---",
		"":                      "",
		strings.Repeat("长", 70): strings.Repeat("长", 64),
	} {
		if got := HookTitle("", text); got != want {
			t.Errorf("%q = %q，应为 %q", text, got, want)
		}
	}
}

// 字段不对时说的是推送里的字段名，不是本系统内部的。
func TestHookFieldNames(t *testing.T) {
	e := newEnv(t)
	for _, x := range []struct{ format, body, field string }{
		{"wecom", `{"msgtype":"text","text":{"content":" "}}`, "text.content"}, {"wecom", `{"msgtype":"markdown","markdown":{"content":""}}`, "markdown.content"},
		{"dingtalk", `{"msgtype":"markdown","markdown":{"title":"a","text":""}}`, "markdown.text"}, {"native", `{"kind":"text","content":{"text":""}}`, "content.text"},
	} {
		_, path := e.robot(t, fmt.Sprintf(`{"name":"%s%d","format":%q}`, x.format, len(x.field), x.format))
		if _, got := e.hook(t, path, x.body, 400, "invalid_request"); !strings.Contains(got.ErrMsg, "："+x.field+"（required）") {
			t.Errorf("%s = %s，应有 %s", x.body, got.ErrMsg, x.field)
		}
	}
}

// 钉钉的加签脚本把 &timestamp=…&sign=… 直接接在地址后面；签名没编码、里面有斜杠也认得。没开签名的带了也不校验。
func TestHookSignAppended(t *testing.T) {
	e := newEnv(t)
	made, path := e.robot(t, `{"name":"告警机器人","format":"wecom","sign_enabled":true}`)
	seen := map[bool]bool{}
	for i := 0; len(seen) < 2; i++ {
		ts, secret := strconv.FormatInt(e.now.UnixMilli()+int64(i), 10), made.Credentials.SignSecret
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts + "\n" + secret))
		sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if slash := strings.Contains(sign, "/"); !seen[slash] {
			seen[slash] = true
			e.hook(t, path+"&timestamp="+ts+"&sign="+url.QueryEscape(sign), pushText, 200, "")
			e.hook(t, path+"&timestamp="+ts+"&sign="+sign, pushText, 200, "")
		}
	}
	e.hook(t, path+"&timestamp=1&sign=a/b", pushText, 401, "robot_timestamp_expired")
	_, plain := e.robot(t, `{"name":"构建通知","format":"wecom"}`)
	e.hook(t, plain+"&timestamp=1&sign=a/b", pushText, 200, "")
}

// 签名不对之类的请求不占每分钟 20 条，另有每秒的上限。
func TestHookDeniedLimited(t *testing.T) {
	e := newEnv(t)
	made, path := e.robot(t, `{"name":"告警机器人","format":"wecom","sign_enabled":true}`)
	e.hits, e.audits = map[string]int{}, nil
	for i := range openPerSec + 10 {
		if i < openPerSec {
			e.hook(t, path, pushText, 401, "robot_sign_invalid")
		} else {
			e.hook(t, path, pushText, 429, "rate_limited")
		}
	}
	if key := fmt.Sprintf("hook.denied %d:10.10.2.15", made.Robot.ID); len(e.audits) != 2 || len(e.hits) != 1 || e.hits[key] != openPerSec+10 || len(e.counted) != 0 {
		t.Errorf("写了 %d 条日志，计数 %v %v", len(e.audits), e.hits, e.counted)
	}
}

func TestHookChecks(t *testing.T) {
	e := newEnv(t)
	made, path := e.robot(t, `{"name":"告警机器人","format":"wecom","sign_enabled":true,"ip_allowlist":["10.10.2.0/24"]}`)
	one := fmt.Sprintf("%s/%d", alarmRobots, made.Robot.ID)
	signed := func(at time.Time) string {
		ts, secret := fmt.Sprint(at.UnixMilli()), made.Credentials.SignSecret
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts + "\n" + secret))
		return path + "?timestamp=" + ts + "&sign=" + url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	n := len(e.audits)
	logged := func(want int) {
		t.Helper()
		if got := len(e.audits) - n; got != want {
			t.Errorf("写了 %d 条操作日志，应为 %d", got, want)
		}
		n = len(e.audits)
	}
	e.hook(t, signed(e.now), pushText, 200, "")
	e.hook(t, signed(e.now.Add(4*time.Minute)), pushText, 200, "")
	logged(2)
	if l := e.audits[n-1]; l.Action != "open.robot.push" || l.ActorID != made.Robot.ID || l.Role != "app" || l.IP != "10.10.2.15" || l.Target != fmt.Sprintf("robot:%d", made.Robot.ID) ||
		l.Detail["result"] != "success" || l.Detail["conv_name"] != "监控告警群" {
		t.Errorf("操作日志 = %+v", l)
	}
	var list protocol.RobotAdminListResponse
	e.as(t, li, "GET", adminRobots, "", 200, &list)
	if x := list.Items[0]; x.TodayCount != 2 || x.Robot.LastPushedAt == nil || !x.Robot.LastPushedAt.Equal(e.now) {
		t.Errorf("今日条数和最近推送 = %+v", x)
	}
	for range 3 { // 没通过签名检查的合并成一条
		e.hook(t, path, pushText, 401, "robot_sign_invalid")
	}
	e.hook(t, path+"?timestamp=1&sign=x", pushText, 401, "robot_timestamp_expired")
	e.hook(t, signed(e.now.Add(-6*time.Minute)), pushText, 401, "robot_timestamp_expired")
	e.hook(t, strings.Replace(signed(e.now), "sign=", "sign=A", 1), pushText, 401, "robot_sign_invalid")
	logged(2)
	e.busy = "hook"
	if w, _ := e.hook(t, signed(e.now), pushText, 429, "rate_limited"); w.Header().Get("Retry-After") != "30" {
		t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
	}
	e.busy = ""
	for range 2 { // 过了检查的逐次记
		e.hook(t, signed(e.now), `{}`, 400, "invalid_request")
	}
	logged(3)

	e.as(t, wang, "PATCH", one, `{"ip_allowlist":["10.10.3.1"]}`, 200, nil)
	e.hook(t, signed(e.now), pushText, 403, "robot_ip_not_allowed")
	e.as(t, li, "PUT", "/admin/robots/settings", `{"enabled":true,"scope":"depts","dept_ids":[4]}`, 200, nil)
	e.hook(t, path, pushText, 403, "robot_dept_not_allowed")
	e.as(t, li, "PUT", "/admin/robots/settings", `{"enabled":false,"scope":"all"}`, 200, nil)
	e.hook(t, path, pushText, 403, "feature_disabled")
	e.as(t, wang, "POST", one+"/disable", "", 200, nil)
	e.hook(t, path, pushText, 403, "robot_disabled")
	n = len(e.audits)
	e.as(t, wang, "POST", one+"/reset-key", "", 200, nil)
	e.hook(t, path, pushText, 404, "not_found")
	e.hook(t, "/hooks/robot/x", pushText, 404, "not_found")
	logged(1) // 只有重置地址那一条

	e.as(t, li, "PUT", "/admin/robots/settings", `{"enabled":true,"scope":"all"}`, 200, nil)
	_, path = e.robot(t, `{"name":"构建通知","format":"wecom"}`)
	e.hook(t, path, pushText, 200, "")
	e.exec(t, "UPDATE conversation_members SET status = 'dissolved' WHERE conv_id = ?", alarm)
	e.hook(t, path, pushText, 404, "not_found")
	w := httptest.NewRecorder()
	if e.h.ServeHTTP(w, httptest.NewRequest("GET", path+"&sign=a/b", nil)); w.Code != 405 || w.Header().Get("Allow") != "POST" || !strings.Contains(w.Body.String(), `"errcode":405`) {
		t.Errorf("GET = %d %s", w.Code, w.Body)
	}
}
