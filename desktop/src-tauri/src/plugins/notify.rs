//! 右下角提醒、任务栏闪烁和未读角标（「托盘常驻、通知与开机自启」）。
//!
//! 主窗口（会话在那里跑，隐藏到托盘也照常收消息）决定要不要提醒，把提醒卡片交给 notify_show；
//! 提醒窗口（popup.html，见 popup.rs）用 notify_take 取走排队的卡片，画好后自己调 popup_show。
//! 卡片里的“打开会话”“快速回复”由两个页面经事件直接对话（notify://open、notify://reply），不经过这里。

use std::sync::Mutex;

use tauri::image::Image;
use tauri::ipc::{InvokeBody, Request};
use tauri::{AppHandle, Emitter, Manager, State, UserAttentionType};

/// 提醒窗口的标签。
pub const LABEL: &str = "notify";
/// 发给提醒窗口：有新卡片，调 notify_take 取。
pub const CARD_EVENT: &str = "notify://card";
/// 排队等提醒窗口取走的卡片最多留这么多，再多就丢最早的（窗口一直没加载好时不无限堆积）。
const MAX_PENDING: usize = 20;
/// 未读角标的边长：页面画好 32 × 32 的 RGBA 交过来。
pub const BADGE_SIZE: u32 = 32;

#[derive(Default)]
pub struct NotifyState {
    pending: Mutex<Vec<serde_json::Value>>,
}

/// 新的提醒卡片（内容由页面定，Rust 不看）。提醒窗口第一次用到时才建。
#[tauri::command]
pub fn notify_show(app: AppHandle, state: State<'_, NotifyState>, card: serde_json::Value) -> Result<(), String> {
    {
        let mut pending = state.pending.lock().unwrap_or_else(|e| e.into_inner());
        pending.push(card);
        let over = pending.len().saturating_sub(MAX_PENDING);
        pending.drain(..over);
    }
    let existed = app.get_webview_window(LABEL).is_some();
    super::popup::ensure(&app, LABEL, "消息提醒")?;
    // 新建的窗口加载好后自己来取
    if existed {
        app.emit_to(LABEL, CARD_EVENT, ()).map_err(|e| e.to_string())?;
    }
    Ok(())
}

/// 提醒窗口取走排队的卡片。
#[tauri::command]
pub fn notify_take(state: State<'_, NotifyState>) -> Vec<serde_json::Value> {
    std::mem::take(&mut *state.pending.lock().unwrap_or_else(|e| e.into_inner()))
}

/// 任务栏图标闪烁（个人设置「任务栏图标闪烁」）：主窗口开着但不在前台时闪几下，之后一直高亮到用户切回来。
/// 主窗口隐藏在托盘里时没有任务栏图标，不闪。
#[tauri::command]
pub fn notify_attention(app: AppHandle) -> Result<(), String> {
    let Some(w) = app.get_webview_window("main") else {
        return Ok(());
    };
    if w.is_visible().unwrap_or(false) && !w.is_focused().unwrap_or(true) {
        w.request_user_attention(Some(UserAttentionType::Informational)).map_err(|e| e.to_string())?;
    }
    Ok(())
}

/// 任务栏图标上的未读角标：请求体是页面画好的 32 × 32 RGBA；空的表示去掉角标。
#[tauri::command]
pub fn taskbar_badge(app: AppHandle, request: Request<'_>) -> Result<(), String> {
    let InvokeBody::Raw(rgba) = request.body() else {
        return Err("角标数据格式不对".into());
    };
    let icon = match rgba.len() {
        0 => None,
        n if n == (BADGE_SIZE * BADGE_SIZE * 4) as usize => Some(Image::new_owned(rgba.clone(), BADGE_SIZE, BADGE_SIZE)),
        _ => return Err("角标数据格式不对".into()),
    };
    #[cfg(windows)]
    if let Some(w) = app.get_webview_window("main") {
        w.set_overlay_icon(icon).map_err(|e| e.to_string())?;
    }
    #[cfg(not(windows))]
    let _ = (app, icon);
    Ok(())
}
