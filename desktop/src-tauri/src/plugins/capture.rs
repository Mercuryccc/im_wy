//! 截图（「截图、标注与桌面端文件集成」）：Rust 截下所有显示器，每块显示器开一个置顶的遮罩窗口，
//! 框选和标注由前端完成（web/apps/client 的 capture.html），结果发到当前会话、复制或保存。
//!
//! 抓屏沿用「验证：Tauri 桌面能力」的做法：一次 GDI 抓取整个虚拟屏幕，再按显示器裁切。
//! 进程按 PER_MONITOR_AWARE_V2 运行，显示器矩形和像素都是物理像素，不做任何缩放；
//! 遮罩窗口按物理像素盖住各自的显示器，页面按“截图宽 ÷ 窗口宽”换算，缩放比例不同的显示器各自正确。
//!
//! 流程：capture_start（输入区按钮、全局快捷键、托盘菜单）→ 截屏 → 建遮罩窗口（先不显示）→
//! 页面取到像素画好后 capture_ready 显示 → 在某块显示器上开始框选时 capture_claim（其他显示器清掉选区）→
//! 发送（capture_put 交出 PNG、capture_send 通知主窗口，主窗口 capture_take 取走后按图片消息发送）、
//! 保存（capture_save）、复制（页面自己写剪贴板）或取消 → capture_close 关掉所有遮罩窗口。

use std::io::Write as _;
use std::path::Path;
use std::sync::{Mutex, MutexGuard};

use serde::{Deserialize, Serialize};
use tauri::ipc::{InvokeBody, Request, Response};
use tauri::{
    AppHandle, Emitter, Manager, PhysicalPosition, PhysicalSize, State, WebviewUrl, WebviewWindow,
    WebviewWindowBuilder,
};

/// 遮罩窗口的标签前缀，后面接显示器序号。
pub const LABEL_PREFIX: &str = "capture-";
/// 发给主窗口：载荷是目标会话 ID，主窗口用 capture_take 取图发送。
pub const SEND_EVENT: &str = "capture://send";
/// 某块显示器开始框选：载荷是它的序号，其他遮罩窗口清掉自己的选区（选区不跨显示器）。
pub const CLAIM_EVENT: &str = "capture://claim";
const NO_SESSION: &str = "截图已经结束";

/// 一块显示器的截图（物理像素，虚拟屏幕坐标，左侧显示器可能为负）。
pub struct Shot {
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
    /// 有效 DPI ÷ 96
    pub scale: f64,
    /// RGBA，顶行在前；交给页面后清空
    pub rgba: Vec<u8>,
}

/// 发送目标：主窗口当前打开、能发消息的会话。
#[derive(Clone, Debug, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Target {
    pub conv_id: i64,
    pub name: String,
}

/// 遮罩页开始时取的信息。
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct FrameInfo {
    width: i32,
    height: i32,
    scale: f64,
    /// 发送到哪个会话（显示名）；没有时不显示“发送到”
    target: Option<String>,
}

#[derive(Default)]
struct Session {
    shots: Vec<Shot>,
    target: Option<Target>,
    /// 页面交出的结果（PNG）
    png: Option<Vec<u8>>,
}

/// 截图状态：同一时间只有一个截图会话。
#[derive(Default)]
pub struct CaptureState {
    session: Mutex<Option<Session>>,
    target: Mutex<Option<Target>>,
    /// 等主窗口取走发送的 PNG
    outbox: Mutex<Option<Vec<u8>>>,
}

fn lock<T>(m: &Mutex<T>) -> MutexGuard<'_, T> {
    m.lock().unwrap_or_else(|e| e.into_inner())
}

fn err(e: impl std::fmt::Display) -> String {
    e.to_string()
}

/// 开始截图；已经在截图时只把遮罩窗口提到前面。
pub async fn start(app: AppHandle) -> Result<(), String> {
    let state = app.state::<CaptureState>();
    {
        let mut session = lock(&state.session);
        if session.is_some() {
            drop(session);
            if let Some(w) = overlays(&app).into_iter().next() {
                let _ = w.set_focus();
            }
            return Ok(());
        }
        *session = Some(Session::default());
    }
    // 先截屏再建窗口，遮罩不会出现在截图里
    let shots = match tauri::async_runtime::spawn_blocking(capture_all).await {
        Ok(Ok(shots)) => shots,
        Ok(Err(e)) => return Err(abort(&app, e)),
        Err(e) => return Err(abort(&app, err(e))),
    };
    let rects: Vec<_> = shots.iter().map(|s| (s.x, s.y, s.width, s.height)).collect();
    if let Some(s) = lock(&state.session).as_mut() {
        s.target = lock(&state.target).clone();
        s.shots = shots;
    }
    for (i, rect) in rects.into_iter().enumerate() {
        if let Err(e) = open_overlay(&app, i, rect) {
            return Err(abort(&app, e));
        }
    }
    Ok(())
}

fn abort(app: &AppHandle, e: String) -> String {
    close(app);
    log::warn!("截图失败：{e}");
    e
}

fn open_overlay(app: &AppHandle, index: usize, (x, y, w, h): (i32, i32, i32, i32)) -> Result<(), String> {
    let win = WebviewWindowBuilder::new(app, format!("{LABEL_PREFIX}{index}"), WebviewUrl::App("capture.html".into()))
        .title("截图")
        .decorations(false)
        .resizable(false)
        .shadow(false)
        .always_on_top(true)
        .skip_taskbar(true)
        .visible(false)
        .build()
        .map_err(err)?;
    // 先移到目标显示器再定尺寸：跨到缩放比例不同的显示器时窗口会被系统按新比例缩放一次，之后按物理像素设回来
    win.set_position(PhysicalPosition::new(x, y)).map_err(err)?;
    win.set_size(PhysicalSize::new(w as u32, h as u32)).map_err(err)?;
    Ok(())
}

fn overlays(app: &AppHandle) -> Vec<WebviewWindow> {
    app.webview_windows()
        .into_iter()
        .filter(|(label, _)| label.starts_with(LABEL_PREFIX))
        .map(|(_, w)| w)
        .collect()
}

/// 关掉所有遮罩窗口、结束截图（取消、发送、保存、复制之后，或遮罩窗口被 Alt + F4 关掉时）。
pub fn close(app: &AppHandle) {
    for w in overlays(app) {
        let _ = w.destroy();
    }
    *lock(&app.state::<CaptureState>().session) = None;
}

fn index_of(window: &WebviewWindow) -> Result<usize, String> {
    window
        .label()
        .strip_prefix(LABEL_PREFIX)
        .and_then(|i| i.parse().ok())
        .ok_or_else(|| "不是截图窗口".to_string())
}

#[tauri::command]
pub async fn capture_start(app: AppHandle) -> Result<(), String> {
    start(app).await
}

/// 主窗口打开或切换会话时告诉 Rust（不能发消息时传空）；截图开始时记下，发送到这里。
#[tauri::command]
pub fn capture_target(state: State<'_, CaptureState>, target: Option<Target>) {
    *lock(&state.target) = target;
}

#[tauri::command]
pub fn capture_info(window: WebviewWindow, state: State<'_, CaptureState>) -> Result<FrameInfo, String> {
    let i = index_of(&window)?;
    let session = lock(&state.session);
    let s = session.as_ref().ok_or(NO_SESSION)?;
    let shot = s.shots.get(i).ok_or(NO_SESSION)?;
    Ok(FrameInfo {
        width: shot.width,
        height: shot.height,
        scale: shot.scale,
        target: s.target.as_ref().map(|t| t.name.clone()),
    })
}

/// 这块显示器的像素（RGBA，顶行在前）；交出后 Rust 不再保留。
#[tauri::command]
pub fn capture_frame(window: WebviewWindow, state: State<'_, CaptureState>) -> Result<Response, String> {
    let i = index_of(&window)?;
    let mut session = lock(&state.session);
    let shot = session.as_mut().and_then(|s| s.shots.get_mut(i)).ok_or(NO_SESSION)?;
    if shot.rgba.is_empty() {
        return Err("截图数据已经取过了".into());
    }
    Ok(Response::new(std::mem::take(&mut shot.rgba)))
}

/// 页面画好截图后调用：显示窗口。显示会抢焦点，焦点总交给鼠标所在显示器上已经显示的遮罩窗口（Esc、Enter 由它接收）。
#[tauri::command]
pub fn capture_ready(app: AppHandle, window: WebviewWindow, state: State<'_, CaptureState>) -> Result<(), String> {
    index_of(&window)?;
    window.show().map_err(err)?;
    let p = app.cursor_position().map_err(err)?;
    let at = lock(&state.session)
        .as_ref()
        .ok_or(NO_SESSION)?
        .shots
        .iter()
        .position(|s| contains((s.x, s.y, s.width, s.height), p.x, p.y));
    if let Some(w) = at.and_then(|i| app.get_webview_window(&format!("{LABEL_PREFIX}{i}"))) {
        if w.is_visible().unwrap_or(false) {
            w.set_focus().map_err(err)?;
        }
    }
    Ok(())
}

fn contains((x, y, w, h): (i32, i32, i32, i32), px: f64, py: f64) -> bool {
    px >= x as f64 && px < (x + w) as f64 && py >= y as f64 && py < (y + h) as f64
}

/// 在这块显示器上开始框选：通知其他遮罩窗口清掉选区。
#[tauri::command]
pub fn capture_claim(app: AppHandle, window: WebviewWindow) -> Result<(), String> {
    let i = index_of(&window)?;
    let _ = window.set_focus();
    app.emit(CLAIM_EVENT, i).map_err(err)
}

/// 页面交出截图结果（PNG，请求体是原始字节）。
#[tauri::command]
pub fn capture_put(state: State<'_, CaptureState>, request: Request<'_>) -> Result<(), String> {
    let InvokeBody::Raw(png) = request.body() else {
        return Err("截图数据格式不对".into());
    };
    if !png.starts_with(b"\x89PNG") {
        return Err("截图数据格式不对".into());
    }
    lock(&state.session).as_mut().ok_or(NO_SESSION)?.png = Some(png.clone());
    Ok(())
}

/// 发送：结果交给主窗口（capture://send），关掉遮罩窗口。
#[tauri::command]
pub fn capture_send(app: AppHandle, state: State<'_, CaptureState>) -> Result<(), String> {
    let (png, target) = {
        let mut session = lock(&state.session);
        let s = session.as_mut().ok_or(NO_SESSION)?;
        let target = s.target.clone().ok_or("没有可以发送的会话")?;
        (s.png.take().ok_or("还没有截图结果")?, target)
    };
    *lock(&state.outbox) = Some(png);
    close(&app);
    app.emit(SEND_EVENT, target.conv_id).map_err(err)
}

/// 主窗口取走要发送的截图（PNG）。
#[tauri::command]
pub fn capture_take(state: State<'_, CaptureState>) -> Result<Response, String> {
    lock(&state.outbox).take().map(Response::new).ok_or_else(|| "截图已经发出".to_string())
}

/// 保存到 <dir>\截图\<name>.png（dir 是文件默认保存位置），返回完整路径。
#[tauri::command]
pub async fn capture_save(state: State<'_, CaptureState>, dir: String, name: String) -> Result<String, String> {
    let png = lock(&state.session)
        .as_mut()
        .and_then(|s| s.png.take())
        .ok_or("还没有截图结果")?;
    tauri::async_runtime::spawn_blocking(move || save_png(Path::new(&dir), &name, &png))
        .await
        .map_err(err)?
}

#[tauri::command]
pub fn capture_close(app: AppHandle) {
    close(&app);
}

/// 写到 <dir>\截图\<name>.png；重名时加序号（name (2).png），不覆盖已有文件。
pub fn save_png(dir: &Path, name: &str, png: &[u8]) -> Result<String, String> {
    if !dir.is_absolute() {
        return Err("保存位置不对，请在设置里重新选择".into());
    }
    if name.is_empty() || name.contains(['\\', '/', ':', '*', '?', '"', '<', '>', '|']) {
        return Err("文件名不对".into());
    }
    let folder = dir.join("截图");
    std::fs::create_dir_all(&folder).map_err(|e| format!("建不了保存文件夹：{e}"))?;
    for n in 1..1000 {
        let path = folder.join(if n == 1 { format!("{name}.png") } else { format!("{name} ({n}).png") });
        match std::fs::OpenOptions::new().write(true).create_new(true).open(&path) {
            Ok(mut f) => {
                f.write_all(png).map_err(|e| format!("保存失败：{e}"))?;
                return Ok(path.to_string_lossy().into_owned());
            }
            Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => continue,
            Err(e) => return Err(format!("保存失败：{e}")),
        }
    }
    Err("同名的截图太多，请换个位置".into())
}

#[cfg(windows)]
pub fn capture_all() -> Result<Vec<Shot>, String> {
    use windows::core::BOOL;
    use windows::Win32::Foundation::{LPARAM, RECT};
    use windows::Win32::Graphics::Gdi::{
        BitBlt, CreateCompatibleBitmap, CreateCompatibleDC, DeleteDC, DeleteObject, EnumDisplayMonitors,
        GetDC, GetDIBits, GetMonitorInfoW, ReleaseDC, SelectObject, BITMAPINFO, BITMAPINFOHEADER,
        DIB_RGB_COLORS, HDC, HMONITOR, MONITORINFO, SRCCOPY,
    };
    use windows::Win32::UI::HiDpi::{
        GetDpiForMonitor, SetProcessDpiAwarenessContext,
        DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, MDT_EFFECTIVE_DPI,
    };
    use windows::Win32::UI::WindowsAndMessaging::{
        GetSystemMetrics, SM_CXVIRTUALSCREEN, SM_CYVIRTUALSCREEN, SM_XVIRTUALSCREEN,
        SM_YVIRTUALSCREEN,
    };

    // 兜底声明（tao 建窗口时已设置过，重复设置返回 false，无害）
    unsafe {
        let _ = SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    }

    // 1. 枚举显示器，记录物理矩形和 DPI
    struct Mon {
        left: i32,
        top: i32,
        right: i32,
        bottom: i32,
        dpi: u32,
    }
    let mut monitors: Vec<Mon> = Vec::new();
    unsafe extern "system" fn enum_cb(
        hmon: HMONITOR,
        _hdc: HDC,
        _rect: *mut RECT,
        lparam: LPARAM,
    ) -> BOOL {
        let list = unsafe { &mut *(lparam.0 as *mut Vec<Mon>) };
        let mut info = MONITORINFO {
            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
            ..Default::default()
        };
        if unsafe { GetMonitorInfoW(hmon, &mut info) }.as_bool() {
            let mut dx = 0u32;
            let mut dy = 0u32;
            unsafe {
                let _ = GetDpiForMonitor(hmon, MDT_EFFECTIVE_DPI, &mut dx, &mut dy);
            }
            list.push(Mon {
                left: info.rcMonitor.left,
                top: info.rcMonitor.top,
                right: info.rcMonitor.right,
                bottom: info.rcMonitor.bottom,
                dpi: dx,
            });
        }
        true.into()
    }
    let enum_ok = unsafe {
        EnumDisplayMonitors(
            None,
            None,
            Some(enum_cb),
            LPARAM(&mut monitors as *mut _ as isize),
        )
    }
    .as_bool();
    if !enum_ok {
        return Err("枚举显示器失败".into());
    }
    if monitors.is_empty() {
        return Err("没有找到显示器".into());
    }

    // 2. 抓整个虚拟屏幕（物理像素）
    let (vx, vy, vw, vh) = unsafe {
        (
            GetSystemMetrics(SM_XVIRTUALSCREEN),
            GetSystemMetrics(SM_YVIRTUALSCREEN),
            GetSystemMetrics(SM_CXVIRTUALSCREEN),
            GetSystemMetrics(SM_CYVIRTUALSCREEN),
        )
    };
    if vw <= 0 || vh <= 0 {
        return Err("虚拟屏幕尺寸异常".into());
    }
    let cleanup = |screen_dc: HDC, mem_dc: HDC, bmp: windows::Win32::Graphics::Gdi::HBITMAP, old: windows::Win32::Graphics::Gdi::HGDIOBJ| unsafe {
        SelectObject(mem_dc, old);
        let _ = DeleteObject(windows::Win32::Graphics::Gdi::HGDIOBJ(bmp.0));
        let _ = DeleteDC(mem_dc);
        let _ = ReleaseDC(None, screen_dc);
    };
    let screen_dc = unsafe { GetDC(None) };
    let mem_dc = unsafe { CreateCompatibleDC(Some(screen_dc)) };
    let bmp = unsafe { CreateCompatibleBitmap(screen_dc, vw, vh) };
    let old = unsafe { SelectObject(mem_dc, windows::Win32::Graphics::Gdi::HGDIOBJ(bmp.0)) };
    if let Err(e) = unsafe { BitBlt(mem_dc, 0, 0, vw, vh, Some(screen_dc), vx, vy, SRCCOPY) } {
        cleanup(screen_dc, mem_dc, bmp, old);
        return Err(format!("抓屏失败: {e}"));
    }

    // 3. 取像素（BGRA，顶行在前）
    let mut bi = BITMAPINFO {
        bmiHeader: BITMAPINFOHEADER {
            biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
            biWidth: vw,
            biHeight: -vh, // 负值 = 顶行在前
            biPlanes: 1,
            biBitCount: 32,
            biCompression: 0, // BI_RGB
            biSizeImage: 0,
            ..Default::default()
        },
        ..Default::default()
    };
    let mut pixels = vec![0u8; (vw * vh * 4) as usize];
    let got = unsafe {
        GetDIBits(
            mem_dc,
            bmp,
            0,
            vh as u32,
            Some(pixels.as_mut_ptr() as _),
            &mut bi,
            DIB_RGB_COLORS,
        )
    };
    cleanup(screen_dc, mem_dc, bmp, old);
    if got == 0 {
        return Err("读取屏幕像素失败".into());
    }

    // 4. 按显示器裁切
    let mut shots = Vec::with_capacity(monitors.len());
    for m in &monitors {
        let rect = (m.left - vx, m.top - vy, m.right - m.left, m.bottom - m.top);
        let Some(rgba) = crop_bgra(&pixels, vw, vh, rect) else { continue };
        let dpi = if m.dpi == 0 { 96 } else { m.dpi };
        shots.push(Shot {
            x: m.left,
            y: m.top,
            width: rect.2,
            height: rect.3,
            scale: dpi as f64 / 96.0,
            rgba,
        });
    }
    if shots.is_empty() {
        return Err("没有找到显示器".into());
    }
    Ok(shots)
}

/// 从整块虚拟屏幕的 BGRA 像素（宽 vw、高 vh）里裁出一块，转成不透明的 RGBA（页面直接当 ImageData 用）。
/// 矩形超出范围或为空时返回 None。
#[cfg_attr(not(windows), allow(dead_code))]
fn crop_bgra(pixels: &[u8], vw: i32, vh: i32, (x, y, w, h): (i32, i32, i32, i32)) -> Option<Vec<u8>> {
    if w <= 0 || h <= 0 || x < 0 || y < 0 || x + w > vw || y + h > vh || pixels.len() < (vw * vh * 4) as usize {
        return None;
    }
    let (stride, w4) = (vw as usize * 4, w as usize * 4);
    let mut rgba = vec![0u8; w4 * h as usize];
    for row in 0..h as usize {
        let src = &pixels[(y as usize + row) * stride + x as usize * 4..][..w4];
        for (d, s) in rgba[row * w4..][..w4].chunks_exact_mut(4).zip(src.chunks_exact(4)) {
            d.copy_from_slice(&[s[2], s[1], s[0], 255]);
        }
    }
    Some(rgba)
}

#[cfg(not(windows))]
pub fn capture_all() -> Result<Vec<Shot>, String> {
    Err("截图能力只在 Windows 上实现".into())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn save_png_numbers_duplicates() {
        let dir = std::env::temp_dir().join(format!("im-capture-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let a = save_png(&dir, "2026-12-21 10.42", b"\x89PNG1").unwrap();
        let b = save_png(&dir, "2026-12-21 10.42", b"\x89PNG2").unwrap();
        assert!(a.ends_with("2026-12-21 10.42.png"));
        assert!(b.ends_with("2026-12-21 10.42 (2).png"));
        assert_eq!(std::fs::read(&a).unwrap(), b"\x89PNG1");
        assert!(save_png(&dir, "a/b", b"x").is_err());
        assert!(save_png(Path::new("相对路径"), "a", b"x").is_err());
        std::fs::remove_dir_all(&dir).unwrap();
    }

    #[test]
    fn crop_takes_the_monitor_and_swaps_to_rgba() {
        // 3 × 2 的虚拟屏幕，像素 (列, 行) 的 BGRA = (10 行 + 列, 1, 2, 0)
        let mut px = Vec::new();
        for row in 0..2u8 {
            for col in 0..3u8 {
                px.extend_from_slice(&[10 * row + col, 1, 2, 0]);
            }
        }
        // 右边 2 × 2：每个像素变成 RGBA = (2, 1, 原 B, 255)
        let rgba = crop_bgra(&px, 3, 2, (1, 0, 2, 2)).unwrap();
        assert_eq!(rgba, [2, 1, 1, 255, 2, 1, 2, 255, 2, 1, 11, 255, 2, 1, 12, 255]);
        assert!(crop_bgra(&px, 3, 2, (2, 0, 2, 2)).is_none(), "超出右边");
        assert!(crop_bgra(&px, 3, 2, (0, 0, 0, 2)).is_none(), "空矩形");
    }

    #[test]
    fn contains_uses_half_open_rect() {
        assert!(contains((-1920, 0, 1920, 1080), -1.0, 0.0));
        assert!(!contains((-1920, 0, 1920, 1080), 0.0, 0.0));
    }
}
