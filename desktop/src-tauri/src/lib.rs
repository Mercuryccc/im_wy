//! 桌面端壳：加载 web/apps/client 的 Vue 界面，Rust 只做浏览器做不到的系统能力。
//!
//! 骨架（Windows 客户端工程骨架）：窗口 + 加载 devUrl（apps/client 的 Vite dev server）。
//! 「验证：Tauri 桌面能力」原型：托盘（关闭到托盘）、截图、SQLCipher 本地库、签名更新；
//! 「直连插件、降级状态机与恢复合并」：服务器不可达时桌面端之间直接收发（p2p）。
//! 「截图、标注与桌面端文件集成」：按本机路径上传、重启后续传（files、journal），下载时选择保存位置（download），
//! 中断后接着下（partial），
//! 截图与遮罩窗口（capture），全局快捷键（hotkey）。
//! 「托盘常驻、通知与开机自启」：托盘与托盘菜单（tray、popup），右下角提醒、任务栏闪烁和未读角标（notify），
//! 开机自启（autostart）。
//! 「桌面端适配与兼容性」：窗口大小跟着屏幕和系统缩放走（fit）。
//! 「安装包、自动更新与下载页」：连接哪台服务器（server），只运行一个程序（instance）。
//! 「工作台 · 工作台页」：用系统默认浏览器打开接入系统（external）。

pub mod plugins;

use tauri::{Manager, WindowEvent};

pub fn run() {
    // 已经开着时叫出那个窗口就退出；开机自启碰上已经开着的，不打扰用户
    #[cfg(windows)]
    let instance = match plugins::instance::claim(plugins::instance::name(), !plugins::autostart::launched_at_boot()) {
        Ok(None) => return,
        Ok(some) => some,
        Err(e) => {
            log::warn!("{e}");
            None
        }
    };
    let mut context = tauri::generate_context!();
    // 开发时页面来自 Vite，由它代理到本机服务端
    let server = plugins::server::configured().filter(|_| !tauri::is_dev());
    if let Some(url) = &server {
        plugins::server::allow(&mut context.config_mut().app.security.csp, url);
    }
    tauri::Builder::default()
        .manage(plugins::files::HashJobs::default())
        .manage(plugins::journal::JournalLock::default())
        .manage(plugins::capture::CaptureState::default())
        .manage(plugins::store::LocalStore::default())
        .manage(plugins::p2p::commands::P2p::default())
        .manage(plugins::tray::TrayState::default())
        .manage(plugins::notify::NotifyState::default())
        .manage(plugins::fit::FitState::default())
        .setup(move |app| {
            // 主窗口在这里建（配置里 create: false），才能先按屏幕定大小、再注入服务器地址
            let main = app
                .config()
                .app
                .windows
                .iter()
                .find(|w| w.label == "main")
                .cloned()
                .ok_or("配置里没有主窗口")?;
            let main = tauri::WebviewWindowBuilder::from_config(app.handle(), &main)?
                // 先按屏幕调好大小再显示，免得闪一下
                .visible(false)
                .initialization_script(plugins::server::init_script(server.as_deref()))
                .build()?;
            if let Err(e) = plugins::fit::apply(&main) {
                log::warn!("按屏幕调整窗口大小失败：{e}");
            }
            // 开机自动启动时只在托盘里，不弹出主窗口
            if !plugins::autostart::launched_at_boot() {
                main.show()?;
            }
            // 组合键由主窗口按个人设置调 hotkeys_set 注册；线程起不来时只是没有全局快捷键
            match plugins::hotkey::start(app.handle().clone()) {
                Ok(hotkeys) => {
                    app.manage(hotkeys);
                }
                Err(e) => log::warn!("{e}"),
            }
            plugins::tray::init(app.handle())?;
            #[cfg(windows)]
            if let Some(instance) = instance {
                let app = app.handle().clone();
                instance.listen(move || {
                    if let Err(e) = plugins::tray::show_main_window(&app) {
                        log::warn!("显示主窗口失败：{e}");
                    }
                });
            }
            // ws.md 规定心跳间隔 25 秒；托盘隐藏时的兜底见 tray.rs
            plugins::tray::start_keepalive(app.handle(), 25);
            Ok(())
        })
        .on_window_event(|window, event| match event {
            // 遮罩窗口被 Alt + F4 关掉 = 取消截图，其他显示器上的一起关
            WindowEvent::CloseRequested { api, .. } if window.label().starts_with(plugins::capture::LABEL_PREFIX) => {
                api.prevent_close();
                plugins::capture::close(window.app_handle());
            }
            _ => plugins::tray::on_window_event(window, event),
        })
        .invoke_handler(tauri::generate_handler![
            plugins::capture::capture_start,
            plugins::capture::capture_target,
            plugins::capture::capture_info,
            plugins::capture::capture_frame,
            plugins::capture::capture_ready,
            plugins::capture::capture_claim,
            plugins::capture::capture_put,
            plugins::capture::capture_send,
            plugins::capture::capture_take,
            plugins::capture::capture_save,
            plugins::capture::capture_close,
            plugins::hotkey::hotkeys_set,
            plugins::tray::tray_update,
            plugins::tray::tray_info,
            plugins::tray::tray_close_to_tray,
            plugins::tray::tray_action,
            plugins::popup::popup_show,
            plugins::popup::popup_hide,
            plugins::notify::notify_show,
            plugins::notify::notify_take,
            plugins::notify::notify_attention,
            plugins::notify::taskbar_badge,
            plugins::autostart::autostart_get,
            plugins::autostart::autostart_set,
            plugins::store::local_db_open,
            plugins::store::local_db_close,
            plugins::store::local_db_call,
            plugins::store::local_wipe,
            plugins::store::secret_get,
            plugins::store::secret_set,
            plugins::updater::verify_update,
            plugins::files::file_stat,
            plugins::files::file_read,
            plugins::files::file_hash,
            plugins::files::file_hash_cancel,
            plugins::files::pick_files,
            plugins::journal::upload_journal_list,
            plugins::journal::upload_journal_save,
            plugins::journal::upload_journal_remove,
            plugins::download::default_save_dir,
            plugins::download::save_dialog,
            plugins::download::pick_folder,
            plugins::download::reveal_path,
            plugins::partial::download_target,
            plugins::partial::download_open,
            plugins::partial::download_write,
            plugins::partial::download_finish,
            plugins::partial::download_discard,
            plugins::external::open_external,
            plugins::idle::system_idle,
            plugins::device::device_name,
            plugins::p2p::commands::p2p_bind,
            plugins::p2p::commands::p2p_open,
            plugins::p2p::commands::p2p_close,
            plugins::p2p::commands::p2p_csr,
            plugins::p2p::commands::p2p_install,
            plugins::p2p::commands::p2p_trust,
            plugins::p2p::commands::p2p_sign,
            plugins::p2p::commands::p2p_request,
            plugins::p2p::commands::p2p_probe,
            plugins::p2p::commands::p2p_discover,
            plugins::p2p::commands::p2p_fetch,
            plugins::p2p::commands::p2p_discard,
            plugins::p2p::commands::p2p_reply,
            plugins::p2p::commands::p2p_inbox_path,
            plugins::p2p::commands::p2p_inbox_put,
            plugins::p2p::commands::p2p_inbox_prune,
            plugins::p2p::commands::p2p_inbox_room,
            plugins::p2p::commands::p2p_inbox_remove,
        ])
        .run(context)
        .expect("桌面端启动失败");
}
