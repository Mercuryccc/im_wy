//! 主窗口的大小跟着屏幕走（「桌面端适配与兼容性」）。
//!
//! 配置里的 1440 × 900 和最小 1280 × 720 都是逻辑像素（系统缩放之后）。1920 × 1080 的屏幕缩放到 150%、200% 时，
//! 逻辑上只剩 1280 × 720、960 × 540，还要去掉任务栏，照配置开窗会伸到屏幕外面，标题栏和输入框都可能够不着。
//! 所以按窗口所在显示器的工作区（任务栏以外）算：
//! - 放得下最小值：窗口不超过工作区，居中；
//! - 连最小值也放不下：最大化，最小值跟着降到工作区大小，页面里放不下的部分可以滚动。
//!
//! 换显示器、改系统缩放、从托盘叫回来时再算一次；用户自己调过的大小只要放得下就不动。

use std::sync::Mutex;

use tauri::{LogicalSize, Manager, PhysicalPosition, PhysicalSize, WebviewWindow};

use super::popup::Rect;

/// 逻辑大小（宽、高）。
pub type Size = (f64, f64);

#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Plan {
    /// 这块屏幕上窗口最小能调到多少（内容区，逻辑像素）。
    pub min: Size,
    /// 窗口大小（内容区，逻辑像素）；最大化时是还原后的大小。
    pub size: Size,
    pub maximize: bool,
}

/// work：工作区（物理像素）；frame：标题栏和边框一共占多少（物理像素）；want：想要的内容区大小；min：配置的最小值。
pub fn plan(work: (u32, u32), frame: (u32, u32), scale: f64, want: Size, min: Size) -> Plan {
    let room = |work: u32, frame: u32| (f64::from(work.saturating_sub(frame)) / scale).floor().max(1.0);
    let avail = (room(work.0, frame.0), room(work.1, frame.1));
    let least = (min.0.min(avail.0), min.1.min(avail.1));
    Plan {
        min: least,
        size: (want.0.clamp(least.0, avail.0), want.1.clamp(least.1, avail.1)),
        maximize: avail.0 < min.0 || avail.1 < min.1,
    }
}

/// 窗口还够得着：上边一条（标题栏的位置）至少有 grab 宽、grab 高落在工作区里。
pub fn reachable(win: Rect, work: Rect, grab: i32) -> bool {
    let across = (win.x + win.w as i32).min(work.x + work.w as i32) - win.x.max(work.x);
    let top = win.y >= work.y - grab / 2 && win.y + grab <= work.y + work.h as i32;
    across >= grab && top
}

/// 在工作区里居中（窗口更大时贴左上角）。
pub fn center(size: (u32, u32), work: Rect) -> (i32, i32) {
    let mid = |start: i32, room: u32, len: u32| start + (room as i32 - len as i32).max(0) / 2;
    (mid(work.x, work.w, size.0), mid(work.y, work.h, size.1))
}

/// 上次按哪块屏幕算的、最小值设成了多少：拖动窗口时位置一直在变，屏幕没换就不用再算。
#[derive(Default)]
pub struct FitState(Mutex<Option<Seen>>);

#[derive(Clone, Copy, PartialEq)]
struct Seen {
    work: Rect,
    scale: f64,
    min: Size,
}

fn seen(win: &WebviewWindow) -> std::sync::MutexGuard<'_, Option<Seen>> {
    win.state::<FitState>().inner().0.lock().unwrap_or_else(|e| e.into_inner())
}

/// 配置里的窗口大小和最小值。
fn configured(win: &WebviewWindow) -> (Size, Size) {
    let app = win.app_handle();
    let cfg = app.config().app.windows.iter().find(|w| w.label == win.label());
    cfg.map_or(((1.0, 1.0), (1.0, 1.0)), |w| {
        ((w.width, w.height), (w.min_width.unwrap_or(1.0), w.min_height.unwrap_or(1.0)))
    })
}

fn screen(win: &WebviewWindow) -> tauri::Result<Option<(Rect, f64)>> {
    let monitor = win.current_monitor()?.or(win.primary_monitor()?);
    Ok(monitor.map(|m| (super::popup::monitor_rect(&m), m.scale_factor())))
}

/// 标题栏抓得住的最小宽度和高度（逻辑像素）。
const GRAB: f64 = 32.0;

/// 按窗口所在的显示器重新算。first：刚建好，一定居中；moving：用户正拖着窗口，只改最小值，不抢着改大小。
pub fn apply(win: &WebviewWindow, first: bool, moving: bool) -> tauri::Result<()> {
    let Some((work, scale)) = screen(win)? else {
        return Ok(());
    };
    let (outer, inner) = (win.outer_size()?, win.inner_size()?);
    let frame = (outer.width.saturating_sub(inner.width), outer.height.saturating_sub(inner.height));
    let maximized = win.is_maximized()?;
    let (want, min) = configured(win);
    let now = inner.to_logical::<f64>(scale);
    // 最大化时现在的大小就是整块屏幕，还原后的大小按配置算
    let base = if first || maximized { want } else { (now.width, now.height) };
    let p = plan((work.w, work.h), frame, scale, base, min);

    let old = seen(win).replace(Seen { work, scale, min: p.min });
    let min_changed = old.map(|s| s.min) != Some(p.min);
    if min_changed {
        // 注意：改最小值会顺带取消最大化（tao 的做法），后面要重新最大化
        win.set_min_size(Some(LogicalSize::new(p.min.0, p.min.1)))?;
    }
    if moving || (maximized && !min_changed) {
        return Ok(());
    }
    let at = win.outer_position()?;
    let too_big = p.size.0 < now.width - 1.0 || p.size.1 < now.height - 1.0;
    let lost = !reachable(Rect { x: at.x, y: at.y, w: outer.width, h: outer.height }, work, (GRAB * scale) as i32);
    if !(first || maximized || too_big || lost) {
        return Ok(());
    }
    let size = LogicalSize::new(p.size.0, p.size.1).to_physical::<u32>(scale);
    win.set_size(PhysicalSize::new(size.width, size.height))?;
    let (x, y) = center((size.width + frame.0, size.height + frame.1), work);
    win.set_position(PhysicalPosition::new(x, y))?;
    // 还原后的大小已经放得下，再最大化
    if p.maximize || maximized {
        win.maximize()?;
    }
    Ok(())
}

/// 主窗口移动、换了缩放比例时调用：换了屏幕才重新算。
pub fn on_change(win: &WebviewWindow) {
    // 还没有算过（窗口正在建）时由 setup 来算
    let Some(last) = *seen(win) else {
        return;
    };
    // 最小化时的位置和大小不是真的，恢复时会再来一次
    if win.is_minimized().unwrap_or(false) {
        return;
    }
    if matches!(screen(win), Ok(Some(now)) if now != (last.work, last.scale)) {
        if let Err(e) = apply(win, false, dragging()) {
            log::warn!("调整窗口大小失败：{e}");
        }
    }
}

#[cfg(windows)]
fn dragging() -> bool {
    use windows::Win32::UI::Input::KeyboardAndMouse::{GetAsyncKeyState, VK_LBUTTON};
    // SAFETY: 只读鼠标左键的状态
    unsafe { GetAsyncKeyState(i32::from(VK_LBUTTON.0)) < 0 }
}

#[cfg(not(windows))]
fn dragging() -> bool {
    false
}
