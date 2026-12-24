package auth

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// SSO 是单点登录会话（*sso.Sessions）：浏览器端登录聊天时建立，退出、下线、改密、停用时结束（docs/api/sso.md「单点登录会话」）。
// 都在调用方的事务 q 里做；返回的 done 在提交后调用，写操作日志。
type SSO interface {
	// ChatLogin 为浏览器端登录聊天建立会话，返回要下发的 Cookie。
	ChatLogin(ctx context.Context, q *db.Queries, l SSOChatLogin) (c SSOCookie, done func(), err error)
	// End 结束会话。
	End(ctx context.Context, q *db.Queries, e SSOEnd) (done func(), err error)
}

// SSOChatLogin 是浏览器端的一次登录。
type SSOChatLogin struct {
	UserID   int64
	DeviceID string
	Cookie   string // 请求带来的 im_sso
	IP       string
	At       time.Time
}

// SSOCookie 是要下发的 im_sso；Value 为空时不下发。
type SSOCookie struct {
	Value  string
	MaxAge int // 秒
}

// SSOEnd 指明结束哪些会话。
type SSOEnd struct {
	UserID  int64
	Devices []string // 记在这些终端下的；为 nil 时是这个账号的全部
	Cookie  string   // 还有请求带来的 im_sso 指向的，不论是谁的；可空
	Reason  string   // 和吊销聊天登录的原因相同
	ByAdmin bool     // 管理员的操作引起的
	IP      string
	At      time.Time
	// 从哪个接入系统退出的和它的协议，不知道时为零值。
	AppID    int64
	Protocol string
}

// SSOEndSwitched 是这个浏览器换了别人登录时的 Reason。
const SSOEndSwitched = "switched"

// SetSSO 接上单点登录会话；不接时登录、退出和它无关。
func (s *MySQLStore) SetSSO(v SSO) { s.sso = v }

// SetSSOCookie 下发 im_sso；maxAge 小于 0 时清除。
func SetSSOCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: protocol.SSOCookieName, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// chatSSO 在登录聊天的事务 tx 里建立单点登录会话。
func (s *Service) chatSSO(ctx context.Context, tx Store, l SSOChatLogin) (SSOCookie, error) {
	st, ok := tx.(*MySQLStore)
	if !ok || st.sso == nil {
		return SSOCookie{}, nil
	}
	c, done, err := st.sso.ChatLogin(ctx, st.q, l)
	st.after = append(st.after, done)
	return c, err
}

// endSSO 在事务 tx 里结束单点登录会话。
func (s *Service) endSSO(ctx context.Context, tx Store, e SSOEnd) error {
	st, ok := tx.(*MySQLStore)
	if !ok || st.sso == nil {
		return nil
	}
	e.At = s.now()
	done, err := st.sso.End(ctx, st.q, e)
	st.after = append(st.after, done)
	return err
}

// endKicked 在终端因 reason 下线时结束单点登录会话。管理员的操作和修改密码结束账号的全部会话，不让旧会话继续登录接入系统；
// 其他的只结束记在这些终端下的。
func (s *Service) endKicked(ctx context.Context, tx Store, userID int64, list []kicked, reason, ip string) error {
	e := SSOEnd{UserID: userID, Reason: reason, IP: ip}
	switch reason {
	case revokeRelogin: // 同一台机器重新登录，会话接着用
		return nil
	case protocol.WSKickPasswordChanged:
	case protocol.WSKickAdmin, protocol.WSKickAccountDisabled, protocol.WSKickDeviceRemoved, protocol.CARevokeDeviceWiped:
		e.ByAdmin = true
	default:
		e.Devices = []string{}
		for _, k := range list {
			e.Devices = append(e.Devices, k.deviceID)
		}
	}
	return s.endSSO(ctx, tx, e)
}
