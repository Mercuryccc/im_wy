package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

// unread 是每个人的未读公告数；没有这个人时出错。
type unread map[int64]int

func (u unread) Unread(_ context.Context, userID int64) (int, error) {
	n, ok := u[userID]
	if !ok {
		return 0, errors.New("数据库断开")
	}
	return n, nil
}

func TestApps(t *testing.T) {
	var user int64
	login := func(c *gin.Context) {
		if user == 0 {
			httpapi.WriteError(c, http.StatusUnauthorized, protocol.Error{Code: protocol.CodeUnauthorized, Msg: "请先登录"})
			c.Abort()
		}
	}
	r := httpapi.NewRouter(NewHandler(unread{9: 2, 17: 0}, login, func(*gin.Context) int64 { return user }).Register)
	get := func(id int64) *httptest.ResponseRecorder {
		user = id
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/workbench/apps", nil))
		return w
	}
	for id, badge := range map[int64]int{9: 2, 17: 0} {
		var got protocol.WorkbenchAppsResponse
		if w := get(id); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%d：%d %s", id, w.Code, w.Body)
		}
		want := protocol.WorkbenchAppsResponse{Items: []protocol.WorkbenchApp{
			{Kind: "builtin", Key: "notices", Name: "公告", Desc: "单位和部门公告", Available: true, Badge: badge},
			{Kind: "builtin", Key: "spaces", Name: "文件库", Desc: "部门和群的文件空间", Available: true},
			{Kind: "builtin", Key: "ai", Name: "AI 助手", Desc: "问答、写作和文件库问答", UnavailableMsg: "AI 助手暂不可用"},
		}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%d：%+v", id, got)
		}
	}
	if w := get(0); w.Code != http.StatusUnauthorized {
		t.Errorf("没登录 = %d", w.Code)
	}
	if w := get(21); w.Code != http.StatusInternalServerError {
		t.Errorf("取未读数出错 = %d %s", w.Code, w.Body)
	}
}
