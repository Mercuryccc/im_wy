//! 局域网直连（「降级模式 · 直连插件、降级状态机与恢复合并」）：服务器不可达时，桌面端之间用 TLS 1.3 双向认证直接收发。
//! 连接、帧和校验顺序见 docs/design/降级状态机.md §3、§4；这里不懂会话和群，谁能发、收不收由 @im/core 的 p2p/ 决定。
//!
//! - der：证书请求、证书里要用的几个字段；
//! - keys：设备密钥；
//! - identity：密钥和证书用 DPAPI 加密，按账号保存；
//! - tls：握手时查对方证书；
//! - conn、node：连接、帧、收发请求；
//! - files：按块取文件、断点续传；
//! - vault：收件目录里的文件加密存放；
//! - discover：广播、试连、本机地址；
//! - commands：给前端的命令和事件。

pub mod commands;
pub mod conn;
pub mod der;
pub mod discover;
pub mod files;
pub mod identity;
pub mod keys;
pub mod node;
pub mod tls;
pub mod vault;

use serde::{Deserialize, Serialize};

/// 一台终端。
#[derive(Debug, Clone, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub struct PeerRef {
    pub user_id: i64,
    pub device_id: String,
}

pub fn now_secs() -> i64 {
    std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map_or(0, |d| d.as_secs() as i64)
}
