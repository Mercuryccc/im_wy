package protocol

// WebSocket 帧类型，含义见 docs/api/ws.md。
const (
	FrameAuth = "auth" // 客户端 → 服务端：连接后的第一帧
	FramePing = "ping" // 双向：心跳
	FramePong = "pong" // 双向：心跳应答
	FrameRes  = "res"  // 服务端 → 客户端：请求帧的响应

	FrameMsgSend     = "msg.send"     // 客户端 → 服务端：发送消息（A-07）
	FrameMsgPush     = "msg.push"     // 服务端 → 客户端：新消息推送（A-07）
	FrameMsgRecall   = "msg.recall"   // 客户端 → 服务端：撤回消息（A-08）
	FrameSyncConvs   = "sync.convs"   // 客户端 → 服务端：拉取会话列表（A-07）
	FrameSyncMsgs    = "sync.msgs"    // 客户端 → 服务端：拉取会话消息（A-08）
	FrameSyncOffline = "sync.offline" // 客户端 → 服务端：补传降级期间的消息（A-11）
	FrameReadMark    = "read.mark"    // 客户端 → 服务端：上报已读（A-08）
	FrameConvWatch   = "conv.watch"   // 客户端 → 服务端：声明当前打开的会话（A-08）
	FrameReadPush    = "read.push"    // 服务端 → 客户端：已读变化（A-08）
	FrameEventPush   = "event.push"   // 服务端 → 客户端：事件，含强制下线（A-05、A-08）
	FrameP2PPeers    = "p2p.peers"    // 服务端 → 客户端：降级用的地址表（A-11）
	FrameAIDelta     = "ai.delta"     // 服务端 → 客户端：AI 输出增量（B-21）
)
