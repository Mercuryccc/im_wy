//! 托盘常驻（「托盘常驻、通知与开机自启」）：关闭主窗口时最小化到托盘（个人设置里可关）、
//! 托盘图标上的状态点和提示文字、托盘菜单、隐藏到托盘后的心跳兜底。
//!
//! 托盘菜单按原型「Windows 桌面端：托盘与消息提醒」画在小窗口里（头像、姓名、连接状态、快捷键），
//! 系统自带的菜单画不出这些；窗口见 popup.rs，内容由主窗口经 tray_update 交过来。

use std::sync::{Mutex, MutexGuard};

use serde::{Deserialize, Serialize};
use tauri::image::Image;
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Emitter, Manager, State, WindowEvent};

/// 托盘图标的 ID。
pub const TRAY_ID: &str = "main";
/// 托盘菜单窗口的标签。
pub const MENU_LABEL: &str = "traymenu";
/// 发给菜单窗口：载荷是菜单内容（tray_update 的 menu 原样转发）。
pub const INFO_EVENT: &str = "tray://info";
/// 发给菜单窗口：又点了一次托盘图标，重新量大小并显示。
pub const OPEN_EVENT: &str = "tray://open";
/// 发给主窗口：载荷是 true（免打扰 1 小时）或 false（关闭免打扰）。
pub const DND_EVENT: &str = "tray://dnd";
/// 发给主窗口：打开个人设置。
pub const SETTINGS_EVENT: &str = "tray://settings";
const TITLE: &str = "局域网聊天工作台";

/// 托盘图标上的状态点：在线（绿点）、免打扰（月亮）、连不上服务器（灰点）、没登录（不加点）。
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Deserialize, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Tone {
    #[default]
    None,
    Online,
    Dnd,
    Offline,
}

/// 主窗口交过来的托盘内容。
#[derive(Clone, Debug, Default, Deserialize, Serialize)]
pub struct TrayInfo {
    pub tone: Tone,
    /// 鼠标停在托盘图标上时的提示，如“局域网聊天工作台 · 3 条新消息”。
    pub tooltip: String,
    /// 菜单要显示的内容（姓名、头像、状态、免打扰到几点、快捷键），Rust 不看，原样交给菜单窗口。
    pub menu: serde_json::Value,
}

pub struct TrayState {
    inner: Mutex<Inner>,
}

struct Inner {
    close_to_tray: bool,
    info: TrayInfo,
    /// 打开菜单时鼠标的位置（物理像素），菜单的右下角对着它。
    anchor: Option<(i32, i32)>,
}

impl Default for TrayState {
    fn default() -> Self {
        // 原型「个人设置 · 通用」默认最小化到托盘
        Self { inner: Mutex::new(Inner { close_to_tray: true, info: TrayInfo::default(), anchor: None }) }
    }
}

fn lock(state: &TrayState) -> MutexGuard<'_, Inner> {
    state.inner.lock().unwrap_or_else(|e| e.into_inner())
}

pub(crate) fn menu_anchor(app: &AppHandle) -> Option<(i32, i32)> {
    lock(&app.state::<TrayState>()).anchor
}

/// 建托盘。在 setup 里调用。左键切换主窗口，右键打开菜单。
pub fn init(app: &AppHandle) -> tauri::Result<()> {
    TrayIconBuilder::with_id(TRAY_ID)
        .icon(status_icon(app, Tone::None))
        .tooltip(TITLE)
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click { button, button_state: MouseButtonState::Up, position, .. } = event {
                let app = tray.app_handle();
                match button {
                    MouseButton::Left => {
                        let _ = toggle_main_window(app);
                    }
                    MouseButton::Right => {
                        if let Err(e) = open_menu(app, (position.x as i32, position.y as i32)) {
                            log::warn!("托盘菜单打不开：{e}");
                        }
                    }
                    _ => {}
                }
            }
        })
        .build(app)?;
    Ok(())
}

fn open_menu(app: &AppHandle, at: (i32, i32)) -> Result<(), String> {
    lock(&app.state::<TrayState>()).anchor = Some(at);
    let existed = app.get_webview_window(MENU_LABEL).is_some();
    super::popup::ensure(app, MENU_LABEL, "托盘菜单")?;
    // 新建的窗口加载好后自己取内容、量大小并显示；已有的窗口收到事件后重新量
    if existed {
        app.emit_to(MENU_LABEL, OPEN_EVENT, ()).map_err(|e| e.to_string())?;
    }
    Ok(())
}

fn hide_menu(app: &AppHandle) {
    if let Some(w) = app.get_webview_window(MENU_LABEL) {
        let _ = w.hide();
    }
}

/// 在应用图标的右下角画状态点（原型 .tdot / .tmoon）：先挖一圈透明边，再画点，免打扰的点上画月牙。
pub fn draw_status(rgba: &mut [u8], w: u32, h: u32, tone: Tone) {
    let (fill, moon) = match tone {
        Tone::None => return,
        Tone::Online => ([0x3E, 0x8E, 0x5B], None),
        Tone::Offline => ([0x8A, 0x85, 0x7B], None),
        Tone::Dnd => ([0xEF, 0xEB, 0xE3], Some([0x5E, 0x5A, 0x52])),
    };
    let s = w.min(h) as f32;
    let r = s * 0.24;
    let ring = s * 0.08;
    let (cx, cy) = (w as f32 - r - s * 0.02, h as f32 - r - s * 0.02);
    let x0 = (cx - r - ring).floor().max(0.0) as u32;
    let y0 = (cy - r - ring).floor().max(0.0) as u32;
    const N: u32 = 4;
    for y in y0..h {
        for x in x0..w {
            let (mut cut, mut dot, mut glyph) = (0u32, 0u32, 0u32);
            for sy in 0..N {
                for sx in 0..N {
                    let px = x as f32 + (sx as f32 + 0.5) / N as f32;
                    let py = y as f32 + (sy as f32 + 0.5) / N as f32;
                    let d = ((px - cx).powi(2) + (py - cy).powi(2)).sqrt();
                    cut += u32::from(d <= r + ring);
                    dot += u32::from(d <= r);
                    // 月牙：小圆减去向右上错开的圆
                    let inner = ((px - cx + r * 0.08).powi(2) + (py - cy).powi(2)).sqrt() <= r * 0.58;
                    let bite = ((px - cx - r * 0.28).powi(2) + (py - cy + r * 0.22).powi(2)).sqrt() <= r * 0.48;
                    glyph += u32::from(moon.is_some() && inner && !bite);
                }
            }
            if cut == 0 {
                continue;
            }
            let i = ((y * w + x) * 4) as usize;
            let total = (N * N) as f32;
            // 挖掉的部分（透明边和点）去掉原图，点再按覆盖比例画上去；两块不重叠，不透明度直接相加
            let a_old = rgba[i + 3] as f32 / 255.0 * (1.0 - cut as f32 / total);
            let a_dot = dot as f32 / total;
            let a = a_old + a_dot;
            for c in 0..3 {
                let mix = glyph as f32 / dot.max(1) as f32;
                let dot_c = fill[c] as f32 + moon.map_or(0.0, |m| (m[c] as f32 - fill[c] as f32) * mix);
                let v = if a > 0.0 { (dot_c * a_dot + rgba[i + c] as f32 * a_old) / a } else { 0.0 };
                rgba[i + c] = v.round() as u8;
            }
            rgba[i + 3] = (a.min(1.0) * 255.0).round() as u8;
        }
    }
}

fn status_icon(app: &AppHandle, tone: Tone) -> Image<'static> {
    let base = app.default_window_icon().expect("窗口图标已配置");
    let (w, h) = (base.width(), base.height());
    let mut rgba = base.rgba().to_vec();
    draw_status(&mut rgba, w, h, tone);
    Image::new_owned(rgba, w, h)
}

/// 主窗口在登录状态、连接状态、免打扰、未读数变化时调用。
#[tauri::command]
pub fn tray_update(app: AppHandle, state: State<'_, TrayState>, info: TrayInfo) -> Result<(), String> {
    let old_tone = std::mem::replace(&mut lock(&state).info, info.clone()).tone;
    if let Some(tray) = app.tray_by_id(TRAY_ID) {
        tray.set_tooltip(Some(if info.tooltip.is_empty() { TITLE } else { &info.tooltip })).map_err(|e| e.to_string())?;
        if old_tone != info.tone {
            tray.set_icon(Some(status_icon(&app, info.tone))).map_err(|e| e.to_string())?;
        }
    }
    let _ = app.emit_to(MENU_LABEL, INFO_EVENT, &info.menu);
    Ok(())
}

/// 菜单窗口加载好后取当前内容。
#[tauri::command]
pub fn tray_info(state: State<'_, TrayState>) -> serde_json::Value {
    lock(&state).info.menu.clone()
}

/// 个人设置「关闭主窗口时最小化到托盘」：关掉后点关闭按钮直接退出。
#[tauri::command]
pub fn tray_close_to_tray(state: State<'_, TrayState>, on: bool) {
    lock(&state).close_to_tray = on;
}

/// 菜单里点了某一项（或按 Esc 收起：close）。
#[tauri::command]
pub fn tray_action(app: AppHandle, id: String) {
    hide_menu(&app);
    match id.as_str() {
        "open" => {
            let _ = show_main_window(&app);
        }
        "dnd" | "undnd" => {
            let _ = app.emit_to("main", DND_EVENT, id == "dnd");
        }
        "capture" => {
            let app = app.clone();
            tauri::async_runtime::spawn(async move {
                let _ = super::capture::start(app).await;
            });
        }
        "settings" => {
            let _ = show_main_window(&app);
            let _ = app.emit_to("main", SETTINGS_EVENT, ());
        }
        "quit" => app.exit(0),
        _ => {}
    }
}

pub(crate) fn show_main_window(app: &AppHandle) -> tauri::Result<()> {
    if let Some(w) = app.get_webview_window("main") {
        super::fit::refresh(&w);
        w.show()?;
        w.unminimize()?;
        w.set_focus()?;
    }
    Ok(())
}

pub(crate) fn toggle_main_window(app: &AppHandle) -> tauri::Result<()> {
    if let Some(w) = app.get_webview_window("main") {
        if w.is_visible()? && !w.is_minimized()? {
            w.hide()
        } else {
            show_main_window(app)
        }
    } else {
        Ok(())
    }
}

/// 主窗口和小窗口的窗口事件：主窗口点关闭 = 最小化到托盘（设置里关掉后直接退出）；
/// 菜单失去焦点就收起；小窗口被 Alt + F4 关掉只是隐藏。
pub fn on_window_event(window: &tauri::Window, event: &WindowEvent) {
    let app = window.app_handle();
    match (window.label(), event) {
        ("main", WindowEvent::Moved(_) | WindowEvent::ScaleFactorChanged { .. }) => {
            if let Some(w) = app.get_webview_window("main") {
                super::fit::on_change(&w, matches!(event, WindowEvent::ScaleFactorChanged { .. }));
            }
        }
        ("main", WindowEvent::Resized(_)) => {
            if let Some(w) = app.get_webview_window("main") {
                super::fit::on_resize(&w);
            }
        }
        ("main", WindowEvent::CloseRequested { api, .. }) => {
            if lock(&app.state::<TrayState>()).close_to_tray {
                api.prevent_close();
                let _ = window.hide();
            } else {
                app.exit(0);
            }
        }
        (MENU_LABEL, WindowEvent::Focused(false)) => hide_menu(app),
        (_, WindowEvent::CloseRequested { api, .. }) => {
            api.prevent_close();
            if let Some(w) = app.get_webview_window(window.label()) {
                let _ = super::popup::hide(&w);
            }
        }
        _ => {}
    }
}

/// Rust 侧心跳兜底：WebView 隐藏到托盘后，页面里的 JS 定时器会被节流（长时间隐藏时最小 1 分钟一次），
/// 而 ws.md 要求每 25 秒一个心跳、60 秒收不到帧就断开。这里由 Rust 定时器向页面派发 im-keepalive 事件，
/// 页面收到后让 @im/core 补发到期的 ping、立即执行到期的重连（见 desktop/keepalive.ts）。
pub fn start_keepalive(app: &AppHandle, interval_secs: u64) {
    let handle = app.clone();
    std::thread::Builder::new()
        .name("keepalive".into())
        .spawn(move || loop {
            std::thread::sleep(std::time::Duration::from_secs(interval_secs));
            if let Some(w) = handle.get_webview_window("main") {
                let _ = w.eval("window.dispatchEvent(new Event('im-keepalive'));");
            }
        })
        .expect("启动心跳兜底线程失败");
}
