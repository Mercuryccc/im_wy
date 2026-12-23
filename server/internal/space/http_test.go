package space

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// call 以 user 的身份调接口；want 是 HTTP 状态，out 不为 nil 时解析成功响应。返回失败响应里的错误。
func (e *env) call(t *testing.T, user int64, method, path, body string, want int, out any) protocol.Error {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, "/api/v1/spaces"+path, strings.NewReader(body))
	req.Header.Set("X-User", strconv.FormatInt(user, 10))
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s（%d）= %d %s，应为 %d", method, path, user, w.Code, w.Body, want)
	}
	var eb protocol.ErrorBody
	if want >= 400 {
		if err := json.Unmarshal(w.Body.Bytes(), &eb); err != nil {
			t.Fatal(err)
		}
	} else if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	return eb.Err
}

func wantCode(t *testing.T, got protocol.Error, code string) {
	t.Helper()
	if got.Code != code {
		t.Fatalf("错误码 = %s（%v），应为 %s", got.Code, got.Details, code)
	}
}

func TestHTTPRead(t *testing.T) {
	e := newEnv(t)
	wantCode(t, e.call(t, wang, "GET", "?kind=x", "", 400, nil), protocol.CodeInvalidRequest)
	wantCode(t, e.call(t, wang, "GET", "?dept_id=x", "", 400, nil), protocol.CodeInvalidRequest)
	var list protocol.SpaceListResponse
	e.call(t, wang, "GET", "?dept_id=3", "", 200, &list)
	if len(list.Items) != 1 {
		t.Fatalf("list = %+v", list)
	}
	path := fmt.Sprintf("/%d", list.Items[0].ID)
	var sp protocol.Space
	if e.call(t, wang, "GET", path, "", 200, &sp); sp.ID != list.Items[0].ID || sp.MyPerm != "readwrite" {
		t.Errorf("space = %+v", sp)
	}
	wantCode(t, e.call(t, qian, "GET", path, "", 404, nil), protocol.CodeNotFound)
	wantCode(t, e.call(t, qian, "GET", "/abc", "", 404, nil), protocol.CodeNotFound)
}

func TestGroupSpace(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, "项目周会", wang, li, qian)
	body := fmt.Sprintf(`{"conv_id": %d}`, conv)
	wantCode(t, e.call(t, wang, "POST", "", `{}`, 400, nil), protocol.CodeInvalidRequest)
	wantCode(t, e.call(t, zhang, "POST", "", body, 403, nil), protocol.CodeNotMember)
	wantCode(t, e.call(t, li, "POST", "", body, 403, nil), protocol.CodeForbidden)

	var sp protocol.Space
	e.call(t, wang, "POST", "", body, 201, &sp)
	if sp.Name != "项目周会群空间" || sp.ConvID != conv || sp.MyPerm != "admin" || sp.MemberCount != 3 || sp.QuotaBytes != groupQuota {
		t.Errorf("群空间 = %+v", sp)
	}
	if len(e.pushes) != 1 || !slices.Equal(e.pushes[0].users, []int64{wang, li, qian}) ||
		e.pushes[0].d != (protocol.SpaceUpdatedEvent{Kind: "space_updated", SpaceID: sp.ID}) {
		t.Errorf("推送 = %+v", e.pushes)
	}
	if len(e.audits) != 1 || e.audits[0].Action != "space.open" {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	err := e.call(t, wang, "POST", "", body, 409, nil)
	if wantCode(t, err, protocol.CodeConflict); err.Details["space_id"] != float64(sp.ID) {
		t.Errorf("details = %v", err.Details)
	}
}

// 部门群的“群文件”就是部门空间，不能另开群空间；单聊不能开。
func TestDeptGroupSpace(t *testing.T) {
	e := newEnv(t)
	conv := e.exec(t, "INSERT INTO conversations (type, name, dept_id, created_at, updated_at) VALUES ('group', '信息技术部', 3, ?, ?)", t0, t0)
	direct := e.exec(t, "INSERT INTO conversations (type, direct_key, created_at, updated_at) VALUES ('direct', '9:21', ?, ?)", t0, t0)
	for _, c := range []int64{conv, direct} {
		e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, status, joined_at) VALUES (?, ?, 'active', ?), (?, ?, 'active', ?)",
			c, wang, t0, c, li, t0)
	}
	dept := e.spaceID(t, wang, dept3)
	if got := e.spaceID(t, wang, protocol.SpaceListQuery{ConvID: conv}); got != dept {
		t.Errorf("部门群的空间 = %d，应为 %d", got, dept)
	}
	err := e.call(t, li, "POST", "", fmt.Sprintf(`{"conv_id": %d}`, conv), 409, nil)
	if wantCode(t, err, protocol.CodeConflict); err.Details["space_id"] != float64(dept) {
		t.Errorf("details = %v", err.Details)
	}
	wantCode(t, e.call(t, wang, "POST", "", fmt.Sprintf(`{"conv_id": %d}`, direct), 400, nil), protocol.CodeInvalidRequest)
}
