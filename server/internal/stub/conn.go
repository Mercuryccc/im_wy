package stub

import "github.com/coder/websocket"

// kick 和 closeConn 由 WebSocket 接口桩实现；在那之前没有连接可断开，令牌照常吊销。

func (s *Server) kick(deviceID, reason, msg string) {}

func (s *Server) closeConn(deviceID string, code websocket.StatusCode, reason string) {}
