//! 「验证：Tauri 桌面能力」的桌面能力原型：托盘、截图、SQLCipher 本地库、签名更新。
//!
//! 这些模块是原型，验证通过后在 bg-desktop-tray / ops-installer 按结论实现正式版本；
//! 接口形状（命令名、参数）尽量保持不变，方便前端平移。
//!
//! capture（截图与遮罩窗口）、hotkey（全局快捷键）、files（按路径读文件、算校验值、选择文件）、
//! journal（上传记录）、download（下载时选择保存位置）、partial（下载的临时文件，中断后接着下）是「截图、标注与桌面端文件集成」的正式实现。
//! store（按账号开关本地加密库、DPAPI 保存库密钥和刷新令牌、远程擦除）和 localdb（本地库的表结构、读写、
//! 地址表缓存、保留期清理和本地搜索）是「本地加密库、登录态与本地搜索」的正式实现。
//! tray（托盘常驻和托盘菜单）、popup（托盘菜单、右下角提醒的小窗口）、notify（右下角提醒、任务栏闪烁和
//! 未读角标）、autostart（开机自启）是「托盘常驻、通知与开机自启」的正式实现。
//! p2p（局域网直连：证书、双向 TLS、广播、收发消息和文件）是「直连插件、降级状态机与恢复合并」的正式实现。
//! fit（主窗口的大小跟着屏幕和系统缩放走）是「桌面端适配与兼容性」的正式实现。
//! server（连接哪台服务器）、instance（只运行一个程序）是「安装包、自动更新与下载页」的正式实现。
//! external（用系统默认浏览器打开网址）是「工作台 · 工作台页」的正式实现。
//! idle（电脑空闲多久、有没有锁屏）给在线状态的“离开”用。
//! device（计算机名）给终端列表用。

pub mod autostart;
pub mod capture;
pub mod device;
pub mod download;
pub mod external;
pub mod files;
pub mod fit;
pub mod hotkey;
pub mod idle;
#[cfg(windows)]
pub mod instance;
pub mod journal;
pub mod localdb;
pub mod notify;
pub mod p2p;
pub mod partial;
pub mod popup;
pub mod server;
pub mod store;
pub mod tray;
pub mod updater;
