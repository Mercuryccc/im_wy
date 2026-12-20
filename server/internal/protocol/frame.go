// Package protocol 定义 WebSocket 帧和 REST 请求响应的结构，是前后端协议的唯一来源。
//
// TypeScript 类型由 tygo 生成到 web/packages/protocol（make gen），前端不手写接口类型。
// 每个结构的语义、错误码和示例写在 docs/api/ 下，改结构时同步改文档。
package protocol

import "encoding/json"

// Frame 是 WebSocket 上客户端发出的请求帧和服务端主动推送的帧，统一为 {t, id, d}。
// 请求帧的 id 由客户端在本连接内递增给出；推送帧没有 id。
type Frame struct {
	// T 是帧类型，见 frame_types.go。
	T string `json:"t"`
	// ID 是请求序号，推送帧为 0 且不输出。
	ID int64 `json:"id,omitempty"`
	// D 是帧数据，结构由帧类型决定。
	D json.RawMessage `json:"d,omitempty" tstype:"unknown"`
}

// Response 是服务端对请求帧的响应：t 固定为 "res"，id 与请求帧相同。
// 成功时 ok 为 true、结果放在 d；失败时 ok 为 false、错误放在 err。
type Response struct {
	T   string          `json:"t"`
	ID  int64           `json:"id"`
	OK  bool            `json:"ok"`
	D   json.RawMessage `json:"d,omitempty" tstype:"unknown"`
	Err *Error          `json:"err,omitempty"`
}

// Error 是 WebSocket 响应和 REST 失败响应共用的错误结构。
type Error struct {
	// Code 是机器可读的错误码，客户端只按它判断，见 codes.go 和 docs/api。
	Code string `json:"code"`
	// Msg 是可以直接展示给用户的中文短句，说明发生了什么和怎么办。
	Msg string `json:"msg"`
	// Details 放可用于展示或处理的附加数据，例如剩余尝试次数、锁定截止时间。
	Details map[string]any `json:"details,omitempty" tstype:"{ [key: string]: unknown }"`
}

// ErrorBody 是 REST 接口失败时的响应体：{"err": {...}}。
type ErrorBody struct {
	Err Error `json:"err"`
}
