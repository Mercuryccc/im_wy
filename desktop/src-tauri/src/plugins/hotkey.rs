//! 全局快捷键（「截图、标注与桌面端文件集成」）：截图、显示或隐藏主窗口，组合键在个人设置里改。
//!
//! 用 Win32 的 RegisterHotKey，不引入新的包：注册在一个专门的线程上（不建窗口，WM_HOTKEY 进这个线程的消息队列）。
//! 改组合键时把新设置交给这个线程（WM_APP 唤醒），由它注销旧的、注册新的，并回报哪些被别的程序占用了。

use std::sync::mpsc;
use std::time::Duration;

use tauri::{AppHandle, State};

/// 快捷键对应的动作；序号 + 1 是 RegisterHotKey 的 id。
const ACTIONS: [&str; 2] = ["capture", "toggle"];

const MOD_ALT: u32 = 0x1;
const MOD_CONTROL: u32 = 0x2;
const MOD_SHIFT: u32 = 0x4;

/// 组合键：修饰键（MOD_*）和虚拟键码。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Combo {
    pub mods: u32,
    pub vk: u32,
}

/// 解析 “Ctrl+Alt+A” 这样的组合键（设置页录入时生成）；空串表示不用快捷键。
/// 只接受 Ctrl、Alt、Shift 加一个字母、数字或 F1–F12，且至少有 Ctrl 或 Alt（只按 Shift 会挡住正常打字）。
pub fn parse(s: &str) -> Result<Option<Combo>, String> {
    let s = s.trim();
    if s.is_empty() {
        return Ok(None);
    }
    let mut mods = 0;
    let mut vk = None;
    for part in s.split('+').map(str::trim) {
        match part.to_ascii_uppercase().as_str() {
            "CTRL" | "CONTROL" => mods |= MOD_CONTROL,
            "ALT" => mods |= MOD_ALT,
            "SHIFT" => mods |= MOD_SHIFT,
            key if vk.is_none() => vk = Some(key_code(key).ok_or_else(|| format!("不支持的按键：{part}"))?),
            _ => return Err(format!("组合键只能有一个主键：{s}")),
        }
    }
    let vk = vk.ok_or_else(|| format!("组合键缺少主键：{s}"))?;
    if mods & (MOD_CONTROL | MOD_ALT) == 0 {
        return Err(format!("组合键要包含 Ctrl 或 Alt：{s}"));
    }
    Ok(Some(Combo { mods, vk }))
}

/// 字母、数字是它们的大写 ASCII 码，F1–F12 是 0x70–0x7B。
fn key_code(key: &str) -> Option<u32> {
    match key.as_bytes() {
        [c @ (b'A'..=b'Z' | b'0'..=b'9')] => Some(*c as u32),
        [b'F', n @ ..] => {
            let n: u32 = std::str::from_utf8(n).ok()?.parse().ok()?;
            (1..=12).contains(&n).then_some(0x6F + n)
        }
        _ => None,
    }
}

struct Job {
    combos: [Option<Combo>; 2],
    reply: mpsc::Sender<Vec<&'static str>>,
}

/// 快捷键线程：线程号（PostThreadMessageW 用）和交新设置的通道。
pub struct Hotkeys {
    thread: u32,
    jobs: mpsc::Sender<Job>,
}

fn on_hotkey(app: &AppHandle, id: usize) {
    match id {
        1 => {
            let app = app.clone();
            tauri::async_runtime::spawn(async move {
                // 失败原因已由 capture 记日志；快捷键没有界面可以提示
                let _ = super::capture::start(app).await;
            });
        }
        2 => {
            let _ = super::tray::toggle_main_window(app);
        }
        _ => {}
    }
}

/// 启动快捷键线程（setup 里调用）；组合键由主窗口登录前按个人设置调 hotkeys_set 注册。
#[cfg(windows)]
pub fn start(app: AppHandle) -> Result<Hotkeys, String> {
    use windows::Win32::System::Threading::GetCurrentThreadId;
    use windows::Win32::UI::Input::KeyboardAndMouse::{
        RegisterHotKey, UnregisterHotKey, HOT_KEY_MODIFIERS, MOD_NOREPEAT,
    };
    use windows::Win32::UI::WindowsAndMessaging::{GetMessageW, PeekMessageW, MSG, PM_NOREMOVE, WM_APP, WM_HOTKEY};

    let (jobs, rx) = mpsc::channel::<Job>();
    let (tid_tx, tid_rx) = mpsc::channel();
    std::thread::Builder::new()
        .name("hotkeys".into())
        .spawn(move || {
            let mut msg = MSG::default();
            // 先建好这个线程的消息队列，别的线程才能 PostThreadMessageW 进来
            unsafe {
                let _ = PeekMessageW(&mut msg, None, 0, 0, PM_NOREMOVE);
                let _ = tid_tx.send(GetCurrentThreadId());
            }
            while unsafe { GetMessageW(&mut msg, None, 0, 0) }.0 > 0 {
                match msg.message {
                    WM_HOTKEY => on_hotkey(&app, msg.wParam.0),
                    WM_APP => {
                        while let Ok(job) = rx.try_recv() {
                            let mut taken = Vec::new();
                            for (i, combo) in job.combos.iter().enumerate() {
                                let id = i as i32 + 1;
                                unsafe {
                                    let _ = UnregisterHotKey(None, id);
                                }
                                let Some(c) = combo else { continue };
                                let mods = HOT_KEY_MODIFIERS(c.mods) | MOD_NOREPEAT;
                                if unsafe { RegisterHotKey(None, id, mods, c.vk) }.is_err() {
                                    taken.push(ACTIONS[i]);
                                }
                            }
                            let _ = job.reply.send(taken);
                        }
                    }
                    _ => {}
                }
            }
        })
        .map_err(|e| format!("启动快捷键线程失败：{e}"))?;
    let thread = tid_rx.recv().map_err(|_| "启动快捷键线程失败".to_string())?;
    Ok(Hotkeys { thread, jobs })
}

#[cfg(not(windows))]
pub fn start(_app: AppHandle) -> Result<Hotkeys, String> {
    Err("全局快捷键只在 Windows 上实现".into())
}

/// 设置全局快捷键（写法见 parse，空串 = 不用）。返回被别的程序占用、没注册上的动作（capture、toggle）。
#[tauri::command]
pub async fn hotkeys_set(state: State<'_, Hotkeys>, capture: String, toggle: String) -> Result<Vec<&'static str>, String> {
    let combos = [parse(&capture)?, parse(&toggle)?];
    if combos[0].is_some() && combos[0] == combos[1] {
        return Err("两个快捷键不能相同".into());
    }
    let (reply, rx) = mpsc::channel();
    state.jobs.send(Job { combos, reply }).map_err(|_| "快捷键线程已退出".to_string())?;
    wake(state.thread)?;
    tauri::async_runtime::spawn_blocking(move || rx.recv_timeout(Duration::from_secs(2)))
        .await
        .map_err(|e| e.to_string())?
        .map_err(|_| "设置快捷键超时".to_string())
}

#[cfg(windows)]
fn wake(thread: u32) -> Result<(), String> {
    use windows::Win32::Foundation::{LPARAM, WPARAM};
    use windows::Win32::UI::WindowsAndMessaging::{PostThreadMessageW, WM_APP};
    unsafe { PostThreadMessageW(thread, WM_APP, WPARAM(0), LPARAM(0)) }.map_err(|e| e.to_string())
}

#[cfg(not(windows))]
fn wake(_thread: u32) -> Result<(), String> {
    Err("全局快捷键只在 Windows 上实现".into())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_combos() {
        assert_eq!(parse("Ctrl+Alt+A").unwrap(), Some(Combo { mods: MOD_CONTROL | MOD_ALT, vk: 0x41 }));
        assert_eq!(parse(" ctrl + shift + 1 ").unwrap(), Some(Combo { mods: MOD_CONTROL | MOD_SHIFT, vk: 0x31 }));
        assert_eq!(parse("Alt+F12").unwrap(), Some(Combo { mods: MOD_ALT, vk: 0x7B }));
        assert_eq!(parse("").unwrap(), None);
    }

    #[test]
    fn rejects_bad_combos() {
        for bad in ["A", "Shift+A", "Ctrl+Alt", "Ctrl+A+B", "Ctrl+F13", "Ctrl+Esc", "Ctrl+F0"] {
            assert!(parse(bad).is_err(), "{bad} 应该不接受");
        }
    }
}
