//! 主窗口的大小跟着屏幕走（「桌面端适配与兼容性」）。
//!
//! 配置里的 1440 × 900 和最小 1280 × 720 都是逻辑像素（系统缩放之后）。1920 × 1080 的屏幕缩放到 150%、200% 时，
//! 逻辑上只剩 1280 × 720、960 × 540，还要去掉任务栏，照配置开窗会伸到屏幕外面，标题栏和输入框都可能够不着。
//! 所以按窗口所在显示器的工作区（任务栏以外）算：
//! - 放得下最小值：窗口不超过工作区，居中；
//! - 连最小值也放不下：最大化，最小值跟着降到工作区大小，页面里放不下的部分可以滚动。
//!
//! 换显示器、改系统缩放、从托盘叫回来时再算一次；用户自己调过的大小只要放得下就不动，伸出工作区的只平移回来，
//! 用户自己拖过去的位置不动。最大化时算过的，还原后按还原出来的大小再算一次。
//! 收到“缩放变了”时 tao 还没有改窗口大小，拖动时用户还没松手，所以先记下，等一会再按最终的大小算。

use std::sync::{Mutex, MutexGuard};
use std::time::Duration;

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

/// 一块屏幕：工作区（物理像素）和缩放比例。
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Screen {
    pub work: Rect,
    pub scale: f64,
}

/// 窗口现在的样子（物理像素）。
#[derive(Clone, Copy, Debug)]
pub struct Now {
    pub outer: Rect,
    pub inner: (u32, u32),
    pub maximized: bool,
}

/// 平移到工作区里（窗口更大时贴左上角）；已经在里面的不动。贴边的窗口有隐形边框，外框本来就伸出去几个像素，
/// 伸出不超过 slack 的不算。
pub fn shift(win: Rect, work: Rect, slack: i32) -> (i32, i32) {
    let fit = |at: i32, len: u32, start: i32, room: u32| {
        let last = start + room as i32 - len as i32;
        if at < start - slack || at > last + slack { at.min(last).max(start) } else { at }
    };
    (fit(win.x, win.w, work.x, work.w), fit(win.y, win.h, work.y, work.h))
}

/// 要怎么改：内容区大小、外框位置（物理像素），改完要不要最大化。
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Change {
    pub size: (u32, u32),
    pub at: (i32, i32),
    pub maximize: bool,
}

/// 标题栏抓得住的最小宽度和高度（逻辑像素）。
const GRAB: f64 = 32.0;
/// 贴边的窗口外框会伸出去约 7 像素（逻辑像素）。
const SLACK: f64 = 8.0;

/// 算这块屏幕上的最小值和要不要改窗口。want、min 是配置的大小和最小值；old_min 是现在设着的最小值，
/// 刚建好时是 None：一定居中。placed：现在的位置是用户刚拖过去的，标题栏够得着就不挪。
pub fn adjust(now: Now, on: Screen, want: Size, min: Size, old_min: Option<Size>, placed: bool) -> (Size, Option<Change>) {
    let Screen { work, scale } = on;
    let frame = (now.outer.w.saturating_sub(now.inner.0), now.outer.h.saturating_sub(now.inner.1));
    let size = (f64::from(now.inner.0) / scale, f64::from(now.inner.1) / scale);
    // 最大化时现在的大小就是整块屏幕，还原后的大小按配置算
    let base = if old_min.is_none() || now.maximized { want } else { size };
    let p = plan((work.w, work.h), frame, scale, base, min);
    let needed = if now.maximized {
        old_min != Some(p.min)
    } else {
        // 贴边的窗口：左右、底下各有一条隐形边框在工作区外（贴上半边时左右都伸出去），不算太大
        let slack = (SLACK * scale) as u32;
        let too_big = now.outer.w > work.w + 2 * slack || now.outer.h > work.h + slack;
        old_min.is_none() || too_big || !reachable(now.outer, work, (GRAB * scale) as i32)
    };
    if !needed && !now.maximized && !placed {
        let at = shift(now.outer, work, (SLACK * scale) as i32);
        let moved = at != (now.outer.x, now.outer.y);
        return (p.min, moved.then_some(Change { size: now.inner, at, maximize: false }));
    }
    let px = |v: f64| (v * scale).round() as u32;
    let size = (px(p.size.0), px(p.size.1));
    let change = Change { size, at: center((size.0 + frame.0, size.1 + frame.1), work), maximize: p.maximize || now.maximized };
    (p.min, needed.then_some(change))
}

/// 上次按哪块屏幕算的、最小值设成了多少：拖动窗口时位置一直在变，屏幕没换就不用再算。
#[derive(Default)]
pub struct Track {
    done: Option<(Screen, Size)>,
    /// 缩放变过，还没有按最终的大小算。
    stale: bool,
    /// 已经在等着算了。
    waiting: bool,
    /// 等的时候用户拖着窗口：位置是他自己放的。
    dragged: bool,
    /// 上次算的时候是最大化的：还原出来的大小、位置还没有看过。
    maximized: bool,
}

impl Track {
    /// 窗口移动或缩放变了（rescaled）；返回 true 时过一会调用 settle。
    pub fn changed(&mut self, on: Screen, rescaled: bool) -> bool {
        self.stale |= rescaled;
        // 还没有算过（窗口正在建）时由 setup 来算
        let start = !self.waiting && self.due(on);
        self.waiting |= start;
        start
    }

    /// 从最大化变成普通窗口：要按还原出来的大小再算。
    pub fn restored(&self, maximized: bool) -> bool {
        self.maximized && !maximized
    }

    /// 窗口正被拖着。没有在等着算的不用记：之后的变化和这次拖动没有关系。
    pub fn drag(&mut self) {
        self.dragged |= self.waiting;
    }

    fn due(&self, on: Screen) -> bool {
        self.done.is_some_and(|(last, _)| self.stale || last != on)
    }

    /// 等的时间到了：现在要不要算。busy（用户还拖着窗口）时返回 None，再等一会。
    pub fn settle(&mut self, on: Option<Screen>, busy: bool) -> Option<bool> {
        self.dragged |= busy;
        self.waiting = busy;
        let due = on.is_some_and(|on| self.due(on));
        // 拖过去又拖回来、按 Esc 取消的：不用算，记号也作废
        self.dragged &= busy || due;
        (!busy).then_some(due)
    }

    /// 开始算，返回现在设着的最小值、位置是不是用户刚拖过去的。
    /// 改窗口时又引起的缩放变化要另算一次，所以在这里清掉标记，不在算完后清。
    pub fn start(&mut self) -> (Option<Size>, bool) {
        self.stale = false;
        self.maximized = false;
        (self.done.map(|(_, min)| min), std::mem::take(&mut self.dragged))
    }

    /// 按这块屏幕算完、改完了；maximized：改完后是最大化的。
    pub fn finish(&mut self, on: Screen, min: Size, maximized: bool) {
        self.done = Some((on, min));
        self.maximized = maximized;
    }
}

#[derive(Default)]
pub struct FitState(Mutex<Track>);

fn track(win: &WebviewWindow) -> MutexGuard<'_, Track> {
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

fn screen(win: &WebviewWindow) -> tauri::Result<Option<Screen>> {
    let monitor = win.current_monitor()?.or(win.primary_monitor()?);
    Ok(monitor.map(|m| Screen { work: super::popup::monitor_rect(&m), scale: m.scale_factor() }))
}

/// 按窗口所在的显示器算一次并调整；窗口建好时调用一次，之后由 on_change、refresh 调用。
pub fn apply(win: &WebviewWindow) -> tauri::Result<()> {
    let Some(on) = screen(win)? else {
        return Ok(());
    };
    let (outer, inner, at) = (win.outer_size()?, win.inner_size()?, win.outer_position()?);
    let now = Now {
        outer: Rect { x: at.x, y: at.y, w: outer.width, h: outer.height },
        inner: (inner.width, inner.height),
        maximized: win.is_maximized()?,
    };
    let (want, min) = configured(win);
    let (old_min, placed) = track(win).start();
    let (min, change) = adjust(now, on, want, min, old_min, placed);
    if old_min != Some(min) {
        // 注意：改最小值会顺带取消最大化（tao 的做法），后面要重新最大化
        win.set_min_size(Some(LogicalSize::new(min.0, min.1)))?;
    }
    if let Some(c) = change {
        win.set_size(PhysicalSize::new(c.size.0, c.size.1))?;
        win.set_position(PhysicalPosition::new(c.at.0, c.at.1))?;
        // 还原后的大小已经放得下，再最大化
        if c.maximize {
            win.maximize()?;
        }
    }
    // 改完才记下：中途出错的，下次移动时再算
    track(win).finish(on, min, change.map_or(now.maximized, |c| c.maximize));
    Ok(())
}

/// 主窗口移动、换了缩放比例（rescaled）时调用：屏幕变了，过一会再算。
pub fn on_change(win: &WebviewWindow, rescaled: bool) {
    let Ok(Some(on)) = screen(win) else {
        return;
    };
    let mut track = track(win);
    let start = track.changed(on, rescaled);
    if dragging() {
        track.drag();
    }
    if start {
        settle_later(win.clone());
    }
}

/// 主窗口大小变了时调用：从最大化还原的，过一会按还原出来的大小再算。
/// 不能看“移动”：还原时先发移动，那时还记着是最大化的。
pub fn on_resize(win: &WebviewWindow) {
    let maximized = win.is_maximized().unwrap_or(true);
    let restored = track(win).restored(maximized);
    if restored {
        on_change(win, true);
    }
}

/// 从托盘叫回来时调用：藏着的时候可能拔了显示器、改了缩放，显示之前先算好，免得闪一下。
/// 显示时 Windows 才改大小的，由 on_change 再算。
pub fn refresh(win: &WebviewWindow) {
    if matches!(screen(win), Ok(Some(on)) if track(win).due(on)) {
        apply_or_log(win);
    }
}

/// 等多久再算。在另一个线程上等：主线程要先把手上的事件处理完，窗口大小才是最终的。
const SETTLE: Duration = Duration::from_millis(150);

fn settle_later(win: WebviewWindow) {
    std::thread::spawn(move || {
        std::thread::sleep(SETTLE);
        let app = win.app_handle().clone();
        let _ = app.run_on_main_thread(move || settle(win));
    });
}

fn settle(win: WebviewWindow) {
    let on = screen(&win).ok().flatten();
    let step = track(&win).settle(on, dragging());
    match step {
        None => settle_later(win),
        Some(true) => apply_or_log(&win),
        Some(false) => {}
    }
}

fn apply_or_log(win: &WebviewWindow) {
    // 最小化时的位置和大小不是真的，恢复时会再来一次
    if win.is_minimized().unwrap_or(false) {
        return;
    }
    if let Err(e) = apply(win) {
        log::warn!("调整窗口大小失败：{e}");
        track(win).stale = true;
    }
}

/// 用户正拖着窗口移动或改大小。看系统的状态，不看按键：左右键可能对调，也可以用键盘移动。
/// 窗口归主线程管，只能在主线程上调用。
#[cfg(windows)]
fn dragging() -> bool {
    use windows::Win32::System::Threading::GetCurrentThreadId;
    use windows::Win32::UI::WindowsAndMessaging::{GetGUIThreadInfo, GUITHREADINFO, GUI_INMOVESIZE};
    let mut info = GUITHREADINFO { cbSize: size_of::<GUITHREADINFO>() as u32, ..Default::default() };
    // SAFETY: 只读本线程的窗口状态，cbSize 已填好
    unsafe { GetGUIThreadInfo(GetCurrentThreadId(), &mut info) }.is_ok() && info.flags.0 & GUI_INMOVESIZE.0 != 0
}

#[cfg(not(windows))]
fn dragging() -> bool {
    false
}
