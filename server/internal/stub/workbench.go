package stub

// 工作台“我的应用”和一次性登录码：docs/api/http/workbench.md 的接口桩。登录码的消费（GET /sso/workbench）在 sso.go。

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const (
	workbenchCodeTTL  = 60 * time.Second
	workbenchCodeRate = 10 // 每人每分钟换取登录码的次数
)

// workbenchState 是工作台的状态。
type workbenchState struct {
	codes map[string]*workbenchCode // 登录码的 SHA-256 → 登录码
}

type workbenchCode struct {
	userID   int64
	appID    int64
	deviceID string
	ip       string
	issuedAt time.Time
}

// workbenchBuiltins 是自带功能，固定按这个顺序排在最前。
var workbenchBuiltins = []protocol.WorkbenchApp{
	{Kind: protocol.WorkbenchKindBuiltin, Key: protocol.WorkbenchBuiltinNotices, Name: "公告", Desc: "单位和部门公告", Available: true},
	{Kind: protocol.WorkbenchKindBuiltin, Key: protocol.WorkbenchBuiltinSpaces, Name: "文件库", Desc: "部门和群的文件空间", Available: true},
	{Kind: protocol.WorkbenchKindBuiltin, Key: protocol.WorkbenchBuiltinAI, Name: "AI 助手", Desc: "问答、写作和文件库问答", Available: true},
}

func workbenchRoutes(s *Server, authed *gin.RouterGroup) {
	authed.GET("/api/v1/workbench/apps", s.workbenchApps)
	authed.POST("/api/v1/workbench/apps/:app_id/login-code", s.workbenchLoginCode)
}

// workbenchOnBench 判断接入系统是否出现在 u 的工作台上：启用、有 sso:login、登记了首页地址、u 在可登录范围内。
func (s *Server) workbenchOnBench(a *appRec, u *user) bool {
	return a != nil && !a.builtin && a.info.Status == protocol.OpenAppStatusActive && appHas(a, protocol.OpenScopeSSOLogin) &&
		a.info.HomeURL != "" && s.appInScope(a.info.VisibleScope, u)
}

func (s *Server) workbenchApps(c *gin.Context) {
	u := s.curUser(c)
	items := append([]protocol.WorkbenchApp{}, workbenchBuiltins...)
	apps := s.appSortedApps()
	// 按登记先后：创建时间，同时创建的按 ID（appSortedApps 已按 ID 排好）。
	sort.SliceStable(apps, func(i, j int) bool { return apps[i].info.CreatedAt.Before(apps[j].info.CreatedAt) })
	for _, a := range apps {
		if s.workbenchOnBench(a, u) {
			items = append(items, protocol.WorkbenchApp{Kind: protocol.WorkbenchKindSSO, AppID: a.info.ID, Name: a.info.Name,
				Desc: a.info.Desc, IconURL: appIconURL(a), HomeURL: a.info.HomeURL, Available: true})
		}
	}
	reply(c, http.StatusOK, protocol.WorkbenchAppsResponse{Items: items,
		PasswordlessEnabled: appSt(s).sso.settings.WorkbenchLoginEnabled}, nil)
}

func (s *Server) workbenchLoginCode(c *gin.Context) {
	st := appSt(s)
	u := s.curUser(c)
	now := s.appNow()
	if !st.sso.settings.WorkbenchLoginEnabled {
		reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeFeatureDisabled, "系统管理员已关闭“从工作台免密打开”", nil))
		return
	}
	if wait := appRateHit(st.rate, "wb:"+strconv.FormatInt(u.id, 10), now, time.Minute, workbenchCodeRate); wait > 0 {
		reply(c, 0, nil, appRateLimited(c, wait, "打开得太频繁了，请稍后再试"))
		return
	}
	id, e := pathID(c, "app_id")
	if e != nil || !s.workbenchOnBench(st.apps[id], u) {
		reply(c, 0, nil, notFoundMsg("无法打开这个系统"))
		return
	}
	for k, old := range st.wb.codes {
		if now.Sub(old.issuedAt) > workbenchCodeTTL {
			delete(st.wb.codes, k)
		}
	}
	code := "wl_" + appRandom(32)
	wc := &workbenchCode{userID: u.id, appID: id, ip: appRemoteIP(c), issuedAt: now}
	if sess := curSession(c); sess != nil {
		wc.deviceID = sess.deviceID
	}
	st.wb.codes[appHash(code)] = wc
	open := appBaseURL(c) + "/sso/workbench?code=" + url.QueryEscape(code) + "&app_id=" + strconv.FormatInt(id, 10)
	reply(c, http.StatusOK, protocol.WorkbenchLoginCodeResponse{Code: code, OpenURL: open,
		ExpiresIn: int(workbenchCodeTTL / time.Second)}, nil)
}
