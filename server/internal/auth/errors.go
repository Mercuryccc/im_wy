package auth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"im/server/internal/protocol"
)

// Error 是业务函数返回给客户端的错误：HTTP 状态和响应体里的 err（docs/api/README.md「请求与响应」）。
// 其他错误都是内部错误，HTTP 层只回 500 internal，细节写服务日志。
type Error struct {
	Status int
	Body   protocol.Error

	lockedUntil time.Time // 这一次输错让账号锁定时不为零，提交事务后据此写操作日志
	wipedOthers []Device  // 已被远程擦除、属于别的账号的终端，也是提交后写日志用
	wipedOn     string    // 收到擦除指令的终端：登录或刷新的人在那台机器上的设备 ID，没有时为空
}

func (e *Error) Error() string { return fmt.Sprintf("%d %s", e.Status, e.Body.Code) }

func newError(status int, code, msg string, details any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: toDetails(details)}}
}

// toDetails 把 details 结构体转成响应里的对象；nil 时不带 details。
func toDetails(v any) map[string]any {
	switch d := v.(type) {
	case nil:
		return nil
	case map[string]any:
		return d
	}
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("details 不能序列化：%v", err))
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		panic(fmt.Sprintf("details 不是对象：%v", err))
	}
	return m
}

func invalidRequest(fields map[string]string) *Error {
	return newError(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

func errUnauthorized() *Error {
	return newError(http.StatusUnauthorized, protocol.CodeUnauthorized, "登录已失效，请重新登录", nil)
}

func errPasswordChangeRequired() *Error {
	return newError(http.StatusForbidden, protocol.CodePasswordChangeRequired, "请先修改密码", nil)
}

func errDeviceWiped(deviceID string) *Error {
	return newError(http.StatusForbidden, protocol.CodeAdminDeviceWiped, "本设备的数据已被管理员清除，请重新登录",
		protocol.AdminDeviceWipedDetails{DeviceID: deviceID})
}
