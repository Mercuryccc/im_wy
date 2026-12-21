package org

import (
	"fmt"
	"net/http"

	"im/server/internal/protocol"
)

// Error 是业务函数返回给客户端的错误：HTTP 状态和响应体里的 err（docs/api/README.md「请求与响应」）。
// 其他错误都是内部错误，HTTP 层只回 500 internal，细节写服务日志。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string { return fmt.Sprintf("%d %s", e.Status, e.Body.Code) }

func invalidRequest(fields map[string]string) *Error {
	return &Error{Status: http.StatusBadRequest, Body: protocol.Error{
		Code: protocol.CodeInvalidRequest, Msg: "请求参数不对", Details: map[string]any{"fields": fields},
	}}
}

func notFound(msg string) *Error {
	return &Error{Status: http.StatusNotFound, Body: protocol.Error{Code: protocol.CodeNotFound, Msg: msg}}
}
