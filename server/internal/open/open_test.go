package open

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

var t0 = time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)

func TestLookup(t *testing.T) {
	conn := mysqltest.New(t)
	add := func(name, scopes, status string, icon any, version int) int64 {
		t.Helper()
		r, err := conn.Exec(`INSERT INTO apps (app_id, name, description, icon, icon_version, scopes, visible_scope, group_ids, ip_allowlist, redirect_uris,
			status, secret_enc, secret_last4, created_by, created_at, updated_at) VALUES (?, ?, '说明', ?, ?, ?, '{}', '[]', '[]', '[]', ?, 'x', '1a2b', 1, ?, ?)`,
			"a_"+status, name, icon, version, scopes, status, t0, t0)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := r.LastInsertId()
		return id
	}
	first := add("巡检脚本", `["sso:login","msg:send"]`, "active", "png", 3)
	off := add("旧系统", `[]`, "disabled", nil, 2) // 图标删掉了，版本号留着
	if first != 1001 {                          // 1、2、3 是自带应用，登记的应用不能用到
		t.Errorf("第一个登记的应用是 %d", first)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	logins := 0
	NewHandler(New(Config{DB: conn}), func(*gin.Context) { logins++ }, nil, func(*gin.Context) int64 { return 1 }).Register(r)
	get := func(query string, want int, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/apps/lookup"+query, nil))
		if w.Code != want {
			t.Fatalf("%.60s = %d %s", query, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var got protocol.OpenLookupResponse
	get(fmt.Sprintf("?app_ids=%d&app_ids=2&app_ids=999&app_ids=%d&app_ids=2&robot_ids=5", first, off), 200, &got)
	if len(got.Apps) != 3 || got.Robots == nil || logins != 1 {
		t.Fatalf("应用信息 = %+v，登录校验 %d 次", got, logins)
	}
	if a := got.Apps[0]; a.ID != first || a.Name != "巡检脚本" || a.Builtin || a.IconURL != "/api/v1/apps/1001/icon?v=3" || a.Status != "active" ||
		!slices.Equal(a.CanDo, []string{"给你发通知和卡片消息", "用你的账号登录该系统"}) || !slices.Equal(a.CannotDo, noReply) {
		t.Errorf("登记的应用 = %+v", a)
	}
	if a := got.Apps[1]; a.ID != protocol.AppIDNoticeAssistant || a.Name != "公告助手" || !a.Builtin || a.Status != "active" || a.IconURL != "" || len(a.CanDo) != 1 {
		t.Errorf("公告助手 = %+v", a)
	}
	if a := got.Apps[2]; a.ID != off || a.Status != "disabled" || a.IconURL != "" || a.CanDo == nil || len(a.CanDo) != 0 {
		t.Errorf("停用的应用 = %+v", a)
	}
	for query, field := range map[string]string{"": `"app_ids":"required"`, "?app_ids=x": `"app_ids":"invalid"`,
		"?app_ids=1&robot_ids=": `"robot_ids":"invalid"`, "?robot_ids=1" + strings.Repeat("&robot_ids=1", 100): `"robot_ids":"too_many"`} {
		var e protocol.ErrorBody
		get(query, 400, &e)
		if b, _ := json.Marshal(e); !strings.Contains(string(b), field) {
			t.Errorf("%.40s = %s，要有 %s", query, b, field)
		}
	}
}

func TestBuiltin(t *testing.T) {
	if p, ok := Builtin(protocol.AppIDSystemNotice); !ok || p.ID != 3 || p.Name != "系统通知" {
		t.Errorf("系统通知 = %+v %v", p, ok)
	}
	if _, ok := Builtin(4); ok {
		t.Error("4 不是自带应用")
	}
}
