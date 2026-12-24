//! 托盘菜单和右下角提醒用的小窗口（「托盘常驻、通知与开机自启」）：按原型「Windows 桌面端：托盘与消息提醒」
//! 的样式画在 popup.html 里，窗口本身无边框、透明、置顶、不进任务栏。
//!
//! 页面量好内容的大小后调 popup_show，Rust 按锚点摆好位置再显示：托盘菜单的右下角对着点托盘图标的位置，
//! 提醒窗口贴着主显示器工作区（任务栏以外）的右下角。提醒窗口显示时不抢焦点，免得打断正在打字的程序。

use tauri::{AppHandle, LogicalSize, Manager, PhysicalPosition, PhysicalSize, WebviewUrl, WebviewWindow, WebviewWindowBuilder};

/// 页面四周留给投影的透明边（逻辑像素），摆位置时从窗口边减掉。
pub const SHADOW_MARGIN: f64 = 16.0;
/// 提醒卡片离工作区右边、下边的距离（原型：任务栏上方 12）。
pub const NOTIFY_GAP: f64 = 12.0;
/// 托盘菜单离工作区边缘的距离（原型：任务栏上方 8）。
pub const MENU_GAP: f64 = 8.0;

/// 窗口的物理矩形：左上角和大小。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Rect {
    pub x: i32,
    pub y: i32,
    pub w: u32,
    pub h: u32,
}

/// 让窗口的右下角落在 corner，再整个挪进工作区里（不越过左边、上边）。
pub fn place(corner: (i32, i32), size: (u32, u32), work: Rect) -> (i32, i32) {
    let right = corner.0.min(work.x + work.w as i32);
    let bottom = corner.1.min(work.y + work.h as i32);
    ((right - size.0 as i32).max(work.x), (bottom - size.1 as i32).max(work.y))
}

/// 矩形四边各向外扩 by（负数是向里收）。
pub fn grow(r: Rect, by: i32) -> Rect {
    Rect { x: r.x - by, y: r.y - by, w: (r.w as i32 + 2 * by).max(0) as u32, h: (r.h as i32 + 2 * by).max(0) as u32 }
}

/// 没有就建一个隐藏的小窗口（页面加载好后自己调 popup_show）。
pub fn ensure(app: &AppHandle, label: &str, title: &str) -> Result<WebviewWindow, String> {
    if let Some(w) = app.get_webview_window(label) {
        return Ok(w);
    }
    WebviewWindowBuilder::new(app, label, WebviewUrl::App("popup.html".into()))
        .title(title)
        .decorations(false)
        .resizable(false)
        .shadow(false)
        .transparent(true)
        .always_on_top(true)
        .skip_taskbar(true)
        .focused(false)
        .visible(false)
        .inner_size(1.0, 1.0)
        .build()
        .map_err(|e| e.to_string())
}

/// 显示器的工作区（任务栏以外，物理像素）。
pub(crate) fn monitor_rect(m: &tauri::Monitor) -> Rect {
    let a = m.work_area();
    Rect { x: a.position.x, y: a.position.y, w: a.size.width, h: a.size.height }
}

/// 按内容大小（逻辑像素，含投影边）摆好位置并显示。托盘菜单要拿到焦点（点别处时收起），提醒窗口不抢焦点。
pub fn show(win: &WebviewWindow, width: f64, height: f64) -> Result<(), String> {
    let app = win.app_handle();
    let menu = win.label() == super::tray::MENU_LABEL;
    let anchor = if menu { super::tray::menu_anchor(app) } else { None };
    let monitor = match anchor {
        Some((x, y)) => app.monitor_from_point(x as f64, y as f64).ok().flatten(),
        None => None,
    }
    .or_else(|| app.primary_monitor().ok().flatten())
    .ok_or("找不到显示器")?;
    let scale = monitor.scale_factor();
    let margin = (SHADOW_MARGIN * scale).round() as i32;
    // 卡片（去掉投影边）离工作区边缘至少留这么多：菜单 8（原型：任务栏上方 8），提醒 12
    let gap = ((if menu { MENU_GAP } else { NOTIFY_GAP }) * scale).round() as i32;
    let area = grow(monitor_rect(&monitor), margin - gap);
    let corner = match anchor {
        // 菜单可见部分的右下角对着鼠标
        Some((x, y)) => (x + margin, y + margin),
        None => (area.x + area.w as i32, area.y + area.h as i32),
    };
    let size = LogicalSize::new(width, height).to_physical::<u32>(scale);
    let (x, y) = place(corner, (size.width, size.height), area);
    // 先挪到目标显示器再定尺寸：跨到缩放比例不同的显示器时，系统会按新比例缩放一次
    win.set_position(PhysicalPosition::new(x, y)).map_err(|e| e.to_string())?;
    win.set_size(PhysicalSize::new(size.width, size.height)).map_err(|e| e.to_string())?;
    if menu {
        win.show().map_err(|e| e.to_string())?;
        win.set_focus().map_err(|e| e.to_string())
    } else {
        show_inactive(win)
    }
}

/// 显示但不激活（Tauri 的 show 会抢焦点）。提醒窗口的显示、隐藏都走这里，不和 Tauri 的可见状态混用。
#[cfg(windows)]
pub fn show_inactive(win: &WebviewWindow) -> Result<(), String> {
    use windows::Win32::UI::WindowsAndMessaging::{
        SetWindowPos, ShowWindow, HWND_TOPMOST, SWP_NOACTIVATE, SWP_NOMOVE, SWP_NOSIZE, SW_SHOWNOACTIVATE,
    };
    let hwnd = win.hwnd().map_err(|e| e.to_string())?;
    // SAFETY: hwnd 是这个窗口的句柄，在窗口销毁前有效
    unsafe {
        let _ = ShowWindow(hwnd, SW_SHOWNOACTIVATE);
        SetWindowPos(hwnd, Some(HWND_TOPMOST), 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE)
            .map_err(|e| e.to_string())
    }
}

#[cfg(not(windows))]
pub fn show_inactive(win: &WebviewWindow) -> Result<(), String> {
    win.show().map_err(|e| e.to_string())
}

pub fn hide(win: &WebviewWindow) -> Result<(), String> {
    #[cfg(windows)]
    if win.label() != super::tray::MENU_LABEL {
        use windows::Win32::UI::WindowsAndMessaging::{ShowWindow, SW_HIDE};
        let hwnd = win.hwnd().map_err(|e| e.to_string())?;
        // SAFETY: 同 show_inactive
        let _ = unsafe { ShowWindow(hwnd, SW_HIDE) };
        return Ok(());
    }
    win.hide().map_err(|e| e.to_string())
}

/// 小窗口的页面量好大小后调用：摆好位置并显示。
#[tauri::command]
pub fn popup_show(window: WebviewWindow, width: f64, height: f64) -> Result<(), String> {
    show(&window, width, height)
}

/// 小窗口的页面没有内容可显示时调用（提醒都关掉了、菜单按了 Esc）。
#[tauri::command]
pub fn popup_hide(window: WebviewWindow) -> Result<(), String> {
    hide(&window)
}
