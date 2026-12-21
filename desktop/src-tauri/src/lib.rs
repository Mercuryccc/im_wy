//! 桌面端壳：加载 web/apps/client 的 Vue 界面，Rust 只做浏览器做不到的系统能力。
//!
//! 骨架（Windows 客户端工程骨架）：窗口 + 加载 devUrl（apps/client 的 Vite dev server）。
//! 「验证：Tauri 桌面能力」原型：托盘（关闭到托盘）、截图、SQLCipher 本地库、签名更新；
//! p2p 仍是空壳，按「验证：降级直连」验证、「直连插件、降级状态机与恢复合并」实现。
//! 「截图、标注与桌面端文件集成」：按本机路径上传、重启后续传（files、journal）。

pub mod plugins;

use tauri::WindowEvent;

pub fn run() {
    tauri::Builder::default()
        .manage(plugins::files::HashJobs::default())
        .manage(plugins::journal::JournalLock::default())
        .setup(|app| {
            plugins::tray::init(app.handle())?;
            // ws.md 规定心跳间隔 25 秒；托盘隐藏时的兜底见 tray.rs
            plugins::tray::start_keepalive(app.handle(), 25);
            Ok(())
        })
        .on_window_event(|window, event| {
            if let WindowEvent::CloseRequested { .. } = event {
                plugins::tray::on_window_event(window, event);
            }
        })
        .invoke_handler(tauri::generate_handler![
            plugins::capture::capture_all_monitors,
            plugins::store::local_db_set,
            plugins::store::local_db_get,
            plugins::updater::verify_update,
            plugins::files::file_stat,
            plugins::files::file_read,
            plugins::files::file_hash,
            plugins::files::file_hash_cancel,
            plugins::files::pick_files,
            plugins::journal::upload_journal_list,
            plugins::journal::upload_journal_save,
            plugins::journal::upload_journal_remove,
        ])
        .run(tauri::generate_context!())
        .expect("桌面端启动失败");
}
