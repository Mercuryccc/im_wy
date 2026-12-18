//! 桌面端 Rust 插件（空壳）。
//!
//! 本交付项只建空壳保证工程可编译；实际功能：
//! - store：本地加密库（「验证：Tauri 桌面能力」原型、「本地加密库、登录态与本地搜索」（im-desktop-store）实现）
//! - p2p：局域网直连（「验证：降级直连」原型、「直连插件、降级状态机与恢复合并」（offline-desktop-p2p）实现）
//! - capture：多显示器截图（「验证：Tauri 桌面能力」原型、「截图、标注与桌面端文件集成」（file-desktop-capture）实现）
//! - tray：托盘常驻（「验证：Tauri 桌面能力」原型、「托盘常驻、通知与开机自启」（bg-desktop-tray）实现）
//! - updater：校验签名后更新（「验证：Tauri 桌面能力」原型、「安装包、自动更新与下载页」（ops-installer）实现）

pub mod capture;
pub mod p2p;
pub mod store;
pub mod tray;
pub mod updater;
