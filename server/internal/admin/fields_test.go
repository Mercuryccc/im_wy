package admin

import (
	"fmt"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

func TestFieldVisibility(t *testing.T) {
	e := newEnv(t)
	type list = protocol.AdminFieldVisibilityList
	type item = protocol.AdminFieldVisibility
	type over = protocol.AdminFieldOverride
	show := func(v list) string {
		var out []string
		for _, i := range v.Items {
			out = append(out, i.Field+"="+i.Scope)
		}
		for _, o := range v.Overrides {
			out = append(out, fmt.Sprint(o.UserID, o.DisplayName, " ", o.Field, "=", o.Scope))
		}
		return strings.Join(out, " ")
	}
	var v list
	want(t, "默认", e.call(t, root, "GET", "/visibility/fields", nil, &v), "200")
	if s := show(v); s != "phone=all extension=all office=all" || v.Overrides == nil {
		t.Errorf("默认 = %s", s)
	}
	items := []item{{Field: "office", Scope: "nobody"}, {Field: "extension", Scope: "all"}, {Field: "phone", Scope: "same_dept"}}
	bad := func(s string) string { return `400 invalid_request {"fields":{` + s + `}}` }
	for _, c := range []struct {
		name string
		req  list
		want string
	}{
		{"没列全", list{Items: items[:2]}, bad(`"items":"incomplete"`)},
		{"不认识的范围", list{Items: []item{items[0], items[1], {Field: "phone", Scope: "x"}}}, bad(`"items":"invalid"`)},
		{"太多", list{Items: items, Overrides: make([]over, 201)}, bad(`"overrides":"too_many"`)},
		{"人不存在", list{Items: items, Overrides: []over{{UserID: 99, Field: "phone", Scope: "all"}}}, bad(`"overrides":"user_not_found"`)},
		{"不认识的字段", list{Items: items, Overrides: []over{{UserID: li, Field: "email", Scope: "all"}}}, bad(`"overrides":"invalid"`)},
		{"重复", list{Items: items, Overrides: []over{{UserID: li, Field: "phone", Scope: "all"}, {UserID: li, Field: "phone", Scope: "nobody"}}}, bad(`"overrides":"duplicate"`)},
	} {
		want(t, c.name, e.call(t, root, "PUT", "/visibility/fields", c.req, nil), c.want)
	}
	e.logs()
	v = list{}
	want(t, "保存", e.call(t, root, "PUT", "/visibility/fields", list{Items: items, Overrides: []over{{UserID: li, Field: "office", Scope: "all", DisplayName: "随便写"},
		{UserID: li, Field: "phone", Scope: "nobody"}, {UserID: wang, Field: "phone", Scope: "all"}}}, &v), "200")
	if s := show(v); s != "phone=same_dept extension=all office=nobody 9王强 phone=all 21李娜 phone=nobody 21李娜 office=all" || e.orgN != 1 {
		t.Errorf("保存后 = %s，推送 %d 次", s, e.orgN)
	}
	if before := e.audits[0].Detail["before"].(list); show(before) != "phone=all extension=all office=all" {
		t.Errorf("日志 = %+v", e.audits[0])
	}
	e.wantLogs(t, "保存", "admin.field_visibility.update")
	v = list{}
	want(t, "再读", e.call(t, root, "GET", "/visibility/fields", nil, &v), "200")
	if len(v.Overrides) != 3 {
		t.Errorf("再读 = %+v", v)
	}
	if raw := e.row(t, "SELECT value FROM settings WHERE name = 'fields'"); strings.Contains(raw, "随便写") || strings.Contains(raw, "李娜") {
		t.Errorf("姓名不该存库：%s", raw)
	}
}
