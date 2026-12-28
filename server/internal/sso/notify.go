package sso

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 单点退出通知（docs/api/sso.md「单点退出」）：结束会话时在同一个事务里给每个登录过的系统投一个任务，im-worker 逐个发送。

const (
	noticeTimeout  = 5 * time.Second  // 一次请求从连接到收到响应最多等多久
	noticeTotal    = 30 * time.Second // 一条通知的全部请求（CAS 每张票据一个）最多用多久
	connectTimeout = 5 * time.Second
	logoutTokenTTL = 2 * time.Minute
	logoutEvent    = "http://schemas.openid.net/event/backchannel-logout"
	noticeTarget   = "sso_notice:" // 操作日志的 target，后面是任务 ID：同一条通知的几次尝试相同
)

// 发退出通知的任务按应用分在几条队列里，每条同时发 2 个：某个系统响应很慢时，只影响和它同一条的。
const noticeQueues = 4

var noticeKinds = func() (out [noticeQueues]task.Kind) {
	for i := range out {
		out[i] = task.Kind{Name: "sso.logout_notify", Queue: "sso.logout", Summary: noticeSummary}
		if i > 0 {
			out[i].Name, out[i].Queue = fmt.Sprintf("%s_%d", out[i].Name, i+1), fmt.Sprintf("%s_%d", out[i].Queue, i+1)
		}
	}
	return out
}()

// NoticeKind 是给应用 appID 发退出通知的任务。
func NoticeKind(appID int64) task.Kind { return noticeKinds[appID%noticeQueues] }

func noticeSummary(payload []byte) string {
	var n notice
	_ = json.Unmarshal(payload, &n)
	return fmt.Sprintf("应用 %d，单点登录会话 %s", n.AppID, n.SessionID)
}

// notice 是任务的内容。票据不放在里面，发送时再从会话里取：任务失败后内容会留在死信里。
type notice struct {
	SessionID string `json:"session_id"`
	AppID     int64  `json:"app_id"`
	UserID    int64  `json:"user_id"`
}

// revoke 在事务 q 里结束会话，开着单点退出时给登录过、登记了退出地址的系统各投一个通知任务。
func (s *Sessions) revoke(ctx context.Context, q *db.Queries, sess *session, at time.Time) error {
	if err := q.RevokeSSOSession(ctx, db.RevokeSSOSessionParams{RevokedAt: nullTime(at), ID: sess.id}); err != nil || len(sess.apps) == 0 {
		return err
	}
	st, err := s.settings.SSOSettings(ctx, q)
	if err != nil || !st.SLOEnabled {
		return err
	}
	ids := make([]int64, len(sess.apps))
	for i, a := range sess.apps {
		ids[i] = a.AppID
	}
	if ids, err = q.SSOAppsWithLogoutURL(ctx, ids); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := task.EnqueueTo(ctx, q, NoticeKind(id), notice{SessionID: sess.sid(), AppID: id, UserID: sess.userID}, at); err != nil {
			return err
		}
	}
	return nil
}

// NoticeClient 返回发退出通知用的 HTTP 客户端：信任系统证书和内网根证书 root（可空），不跟随跳转，不走代理。
func NoticeClient(root *x509.Certificate) *http.Client {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if root != nil {
		pool.AddCert(root)
	}
	return &http.Client{Timeout: noticeTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: connectTimeout}).DialContext, TLSHandshakeTimeout: connectTimeout,
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, MaxIdleConnsPerHost: 2, IdleConnTimeout: time.Minute}}
}

// notify 发一条退出通知，每试一次写一条 sso.logout_notify。
func (s *Service) notify(ctx context.Context, t *task.Task) error {
	var n notice
	if err := t.Decode(&n); err != nil {
		return err
	}
	id, err := hex.DecodeString(n.SessionID)
	if err != nil {
		return task.Permanent(err)
	}
	to, err := s.q.SSONotice(ctx, db.SSONoticeParams{AppID: n.AppID, SessionID: id, UserID: n.UserID})
	if errors.Is(err, sql.ErrNoRows) {
		return task.Permanent(errors.New("应用或账号不存在"))
	} else if err != nil {
		return err
	}
	target := noticeTarget + t.ID.String()
	tried, err := s.q.CountLogoutNotices(ctx, target)
	if err != nil {
		return err
	}
	e := auth.AuditEntry{Action: "sso.logout_notify", Role: protocol.AuditActorSystem, Target: target, TargetLabel: to.AppName, Summary: "单点退出通知 · " + to.DisplayName,
		Detail: map[string]any{"app_id": n.AppID, "app_name": to.AppName, "attempts": tried + 1, "result": protocol.SSOResultSuccess, "user_id": n.UserID, "username": to.Username}}
	proto, tickets := usedProtocol(n.AppID, to)
	if proto != "" {
		e.Detail["protocol"] = proto
	}
	start := time.Now()
	status, err := s.send(ctx, n, to, proto, tickets)
	e.Detail["latency_ms"] = time.Since(start).Milliseconds()
	if status != 0 {
		e.Detail["http_status"] = status
	}
	if err != nil {
		e.Summary += " · " + err.Error()
		e.Detail["result"] = protocol.SSOResultNotifyRetrying
		if t.GivesUp(err) {
			e.Detail["result"] = protocol.SSOResultNotifyFailed
		}
	}
	s.Auditor.Record(context.WithoutCancel(ctx), e)
	return err
}

// samlLogout 是 CAS 的退出请求。
type samlLogout struct {
	XMLName      xml.Name `xml:"samlp:LogoutRequest"`
	Protocol     string   `xml:"xmlns:samlp,attr"`
	Assertion    string   `xml:"xmlns:saml,attr"`
	ID           string   `xml:"ID,attr"`
	Version      string   `xml:"Version,attr"`
	IssueInstant string   `xml:"IssueInstant,attr"`
	NameID       string   `xml:"saml:NameID"`
	SessionIndex string   `xml:"samlp:SessionIndex"`
}

// usedProtocol 返回那次会话登录应用时用的协议和 CAS 的票据：应用以后可能改了协议，或者去掉了单点登录。
// 会话的记录已清理时返回应用现在的协议。
func usedProtocol(appID int64, to db.SSONoticeRow) (proto string, tickets []string) {
	var apps []loggedApp
	_ = json.Unmarshal(to.SessionApps, &apps)
	i := slices.IndexFunc(apps, func(a loggedApp) bool { return a.AppID == appID })
	switch {
	case i < 0:
		return to.SsoProtocol, nil
	case len(apps[i].Tickets) > 0:
		return protocol.SSOProtocolCAS, apps[i].Tickets
	}
	return protocol.SSOProtocolOIDC, nil
}

// send 向应用登记的退出地址发通知：OIDC 发一个退出令牌，CAS 每张票据发一个请求。
// 返回对方的 HTTP 状态，没收到响应时为 0；几张票据里有没成功的，返回最后一次没成功的。
func (s *Service) send(ctx context.Context, n notice, to db.SSONoticeRow, proto string, tickets []string) (status int, err error) {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(s.noticeTotal, noticeTotal))
	defer cancel()
	now := s.now()
	switch {
	case to.LogoutUrl == "":
		return 0, task.Permanent(errors.New("应用已去掉单点退出地址"))
	case proto == protocol.SSOProtocolOIDC:
		if s.Issuer == "" {
			return 0, task.Permanent(errors.New("还没有签发方：没有服务器证书，也没有设 IM_SSO_ISSUER"))
		}
		token, err := s.sign(ctx, "logout+jwt", protocol.SSOLogoutTokenClaims{Iss: s.Issuer, Aud: to.AppID, Iat: now.Unix(), Exp: now.Add(logoutTokenTTL).Unix(),
			Jti: random(), Sub: strconv.FormatInt(n.UserID, 10), Sid: n.SessionID, Events: map[string]map[string]any{logoutEvent: {}}})
		if err != nil {
			return 0, err
		}
		return s.post(ctx, to.LogoutUrl, "logout_token", token)
	case len(tickets) == 0: // 会话的记录已清理
		return 0, task.Permanent(errors.New("找不到登录时的票据"))
	}
	var failed error // 对方不认旧票据时，其余的照样发；从最新的开始，它最可能还登录着
	for _, ticket := range slices.Backward(tickets) {
		body, err := xml.Marshal(samlLogout{Protocol: "urn:oasis:names:tc:SAML:2.0:protocol", Assertion: "urn:oasis:names:tc:SAML:2.0:assertion", ID: "LR-" + random(), Version: "2.0",
			IssueInstant: now.Format(time.RFC3339), NameID: to.Username, SessionIndex: ticket})
		if err != nil {
			return 0, task.Permanent(err)
		}
		got, err := s.post(ctx, to.LogoutUrl, "logoutRequest", string(body))
		if got == 0 || got >= 500 { // 连不上、对方出故障：其余的也发不成，等重试
			return got, err
		}
		if err != nil {
			status, failed = got, err
		} else if failed == nil {
			status = got
		}
	}
	return status, failed
}

func (s *Service) post(ctx context.Context, to, name, value string) (int, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, to, strings.NewReader(url.Values{name: {value}}.Encode()))
	if err != nil {
		return 0, task.Permanent(err)
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.Notices.Do(r)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // 不要地址
		}
		return 0, fmt.Errorf("连不上：%w", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("对方返回 %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// RegisterTasks 登记退出通知和清理会话的任务，由 im-worker 执行。
func (s *Service) RegisterTasks(reg *task.Registry) {
	for i, k := range noticeKinds {
		label := "单点退出通知"
		if i > 0 {
			label += fmt.Sprintf("（%d）", i+1)
		}
		reg.AddQueue(task.QueueConfig{Name: k.Queue, Label: label, Concurrency: 2, Timeout: time.Minute})
		reg.Handle(k, s.notify)
	}
	NewCleaner(s.DB, s.Auditor).RegisterTasks(reg)
}
