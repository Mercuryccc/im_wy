package protocol

// WebSocket 帧类型，含义见 docs/api/ws.md。
const (
	FrameAuth = "auth" // 客户端 → 服务端：连接后的第一帧
	FramePing = "ping" // 双向：心跳
	FramePong = "pong" // 双向：心跳应答
	FrameRes  = "res"  // 服务端 → 客户端：请求帧的响应

	FrameMsgSend     = "msg.send"     // 客户端 → 服务端：发送消息（网关、会话与消息写入）
	FrameMsgPush     = "msg.push"     // 服务端 → 客户端：新消息推送（网关、会话与消息写入）
	FrameMsgRecall   = "msg.recall"   // 客户端 → 服务端：撤回消息（同步、已读、撤回与群管理）
	FrameSyncConvs   = "sync.convs"   // 客户端 → 服务端：拉取会话列表（网关、会话与消息写入）
	FrameSyncMsgs    = "sync.msgs"    // 客户端 → 服务端：拉取会话消息（同步、已读、撤回与群管理）
	FrameSyncOffline = "sync.offline" // 客户端 → 服务端：补传降级期间的消息（证书、地址表与补传）
	FrameReadMark    = "read.mark"    // 客户端 → 服务端：上报已读（同步、已读、撤回与群管理）
	FrameConvWatch   = "conv.watch"   // 客户端 → 服务端：声明当前打开的会话（同步、已读、撤回与群管理）
	FrameReadPush    = "read.push"    // 服务端 → 客户端：已读变化（同步、已读、撤回与群管理）
	FrameEventPush   = "event.push"   // 服务端 → 客户端：事件，含强制下线（账号、登录与终端；同步、已读、撤回与群管理）
	FrameP2PPeers    = "p2p.peers"    // 服务端 → 客户端：降级用的地址表（证书、地址表与补传）
	FrameAIDelta     = "ai.delta"     // 服务端 → 客户端：AI 输出增量（ai 模块与模型接入）
)
