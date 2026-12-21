//! 托盘原型：关闭窗口最小化到托盘、托盘菜单、后台心跳兜底。
//!
//! 验证项（「验证：Tauri 桌面能力」）：托盘常驻过夜不断线；关闭 WebView 后后台节流不暂停心跳。
//! 菜单文案照原型「Windows 桌面端：托盘与消息提醒」。

use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Emitter, Manager, WindowEvent};

/// 托盘菜单项 ID。
const ID_OPEN: &str = "open";
const ID_DND: &str = "dnd";
const ID_CAPTURE: &str = "capture";
const ID_SETTINGS: &str = "settings";
const ID_QUIT: &str = "quit";

/// 建托盘。在 setup 里调用。
pub fn init(app: &AppHandle) -> tauri::Result<()> {
    let open = MenuItem::with_id(app, ID_OPEN, "打开主界面", true, None::<&str>)?;
    // 免打扰的实际生效范围（哪些会话静音）由 @im/core 的会话设置决定，
    // 原型这里只做托盘侧的开关状态；正式逻辑在「同步引擎、发送队列与消息状态」（im-core-sync）与「托盘常驻、通知与开机自启」（bg-desktop-tray）接会话设置。
    let dnd = MenuItem::with_id(app, ID_DND, "免打扰 1 小时", true, None::<&str>)?;
    let capture = MenuItem::with_id(app, ID_CAPTURE, "截图", true, None::<&str>)?;
    let settings = MenuItem::with_id(app, ID_SETTINGS, "设置", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, ID_QUIT, "退出", true, None::<&str>)?;
    let menu = Menu::with_items(app, &[&open, &dnd, &capture, &settings, &quit])?;

    TrayIconBuilder::with_id("main")
        .icon(app.default_window_icon().expect("窗口图标已配置").clone())
        .tooltip("局域网聊天工作台")
        .menu(&menu)
        // 左键点击给 on_tray_icon_event（切换窗口），右键弹菜单
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| on_menu(app, event.id().as_ref()))
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                let _ = toggle_main_window(tray.app_handle());
            }
        })
        .build(app)?;
    Ok(())
}

fn on_menu(app: &AppHandle, id: &str) {
    match id {
        ID_OPEN => {
            let _ = show_main_window(app);
        }
        ID_DND => {
            // 原型：发出事件，前端（@im/core 的会话设置）决定生效范围；
            // 正式版在菜单项上反映当前状态并显示自动恢复时间。
            if let Some(w) = app.get_webview_window("main") {
                let _ = w.emit("tray://dnd-toggled", ());
            }
            log::info!("托盘：免打扰开关已通知界面层");
        }
        ID_CAPTURE => {
            // 原型：通知前端进入截图流程（置顶全屏遮罩由 Vue 完成，file-desktop-capture）；
            // Rust 侧只负责截取屏幕内容。
            if let Some(w) = app.get_webview_window("main") {
                let _ = w.emit("tray://capture-start", ());
            }
            log::info!("托盘：截图入口已通知界面层");
        }
        ID_SETTINGS => {
            let _ = show_main_window(app);
            // 设置页是 apps/client 的个人设置界面（im-web-main），这里只负责打开主界面。
        }
        ID_QUIT => {
            app.exit(0);
        }
        _ => {}
    }
}

fn show_main_window(app: &AppHandle) -> tauri::Result<()> {
    if let Some(w) = app.get_webview_window("main") {
        w.show()?;
        w.unminimize()?;
        w.set_focus()?;
    }
    Ok(())
}

fn toggle_main_window(app: &AppHandle) -> tauri::Result<()> {
    if let Some(w) = app.get_webview_window("main") {
        if w.is_visible()? {
            w.hide()
        } else {
            show_main_window(app)
        }
    } else {
        Ok(())
    }
}

/// 窗口事件：点关闭按钮 = 最小化到托盘（不退出进程）。
pub fn on_window_event(window: &tauri::Window, event: &WindowEvent) {
    if let WindowEvent::CloseRequested { api, .. } = event {
        api.prevent_close();
        let _ = window.hide();
    }
}

/// Rust 侧心跳兜底：WebView 隐藏到托盘后，页面里的 JS 定时器可能被浏览器
/// 节流（长时间隐藏时最小 1 分钟一次），而 ws.md 要求每 25 秒一个心跳。
/// 这里由 Rust 定时器向页面派发事件，@im/core 监听后补发 ping。
/// 正式实现等 im-core-sync 接上同步引擎后按实测结论取舍（见验证文档）。
pub fn start_keepalive(app: &AppHandle, interval_secs: u64) {
    let handle = app.clone();
    std::thread::Builder::new()
        .name("keepalive".into())
        .spawn(move || loop {
            std::thread::sleep(std::time::Duration::from_secs(interval_secs));
            if let Some(w) = handle.get_webview_window("main") {
                // 页面不可见时也要派发；@im/core 里只在自己确实是连接方时发 ping
                let _ = w.eval("window.dispatchEvent(new Event('im-keepalive'));");
            }
        })
        .expect("启动心跳兜底线程失败");
}
