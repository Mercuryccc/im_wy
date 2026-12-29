//! 这台电脑多久没有键盘鼠标操作、有没有锁屏（「即时通讯 · 在线状态」，docs/api/http/org.md「上报空闲」）。
//!
//! 只有页面自己的键盘鼠标事件时，人在用别的程序也会被当成离开，所以按整台电脑算。
//! 只读系统给的时长和锁屏状态，不装键盘鼠标钩子，不知道按了什么。

use serde::Serialize;

#[derive(Debug, Serialize)]
pub struct SystemIdle {
    /// 距离上一次键盘鼠标操作多少毫秒。
    pub idle_ms: u32,
    pub locked: bool,
}

/// 开机以来的毫秒数是 32 位的，约 49.7 天回到 0：回绕以后照样算得对。
#[cfg_attr(not(windows), allow(dead_code))]
fn elapsed(now: u32, last: u32) -> u32 {
    now.wrapping_sub(last)
}

#[tauri::command(async)]
pub fn system_idle() -> Result<SystemIdle, String> {
    #[cfg(windows)]
    {
        Ok(SystemIdle {
            idle_ms: idle_ms().ok_or("没有取到电脑空闲多久")?,
            // 查不到时当作没锁，只按空闲多久算
            locked: locked().unwrap_or(false),
        })
    }
    #[cfg(not(windows))]
    {
        Err("只支持 Windows".into())
    }
}

#[cfg(windows)]
fn idle_ms() -> Option<u32> {
    use windows::Win32::System::SystemInformation::GetTickCount;
    use windows::Win32::UI::Input::KeyboardAndMouse::{GetLastInputInfo, LASTINPUTINFO};

    let mut info = LASTINPUTINFO {
        cbSize: std::mem::size_of::<LASTINPUTINFO>() as u32,
        dwTime: 0,
    };
    // SAFETY: info 在调用期间有效，cbSize 是它的大小
    let ok = unsafe { GetLastInputInfo(&mut info) }.as_bool();
    // SAFETY: 没有参数，只读系统计时
    ok.then(|| elapsed(unsafe { GetTickCount() }, info.dwTime))
}

#[cfg(windows)]
fn locked() -> Option<bool> {
    use windows::core::PWSTR;
    use windows::Win32::System::RemoteDesktop::{
        WTSFreeMemory, WTSQuerySessionInformationW, WTSSessionInfoEx, WTSINFOEXW,
        WTS_CURRENT_SESSION, WTS_SESSIONSTATE_LOCK,
    };

    let mut buffer = PWSTR::null();
    let mut bytes = 0u32;
    // SAFETY: 两个输出参数在调用期间有效；成功时 buffer 由系统分配，下面用 WTSFreeMemory 释放
    unsafe {
        WTSQuerySessionInformationW(None, WTS_CURRENT_SESSION, WTSSessionInfoEx, &mut buffer, &mut bytes).ok()?;
        let info = buffer.as_ptr().cast::<WTSINFOEXW>();
        let flags = (!info.is_null() && bytes as usize >= std::mem::size_of::<WTSINFOEXW>() && (*info).Level == 1)
            .then(|| (*info).Data.WTSInfoExLevel1.SessionFlags);
        WTSFreeMemory(buffer.as_ptr().cast());
        flags.map(|f| f as u32 == WTS_SESSIONSTATE_LOCK)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn 开机计时回绕后照样算得对() {
        assert_eq!(elapsed(700_000, 100_000), 600_000);
        assert_eq!(elapsed(5, u32::MAX - 4), 10);
        assert_eq!(elapsed(7, 7), 0);
    }

    #[cfg(windows)]
    #[test]
    fn 取得到这台电脑的空闲时长() {
        assert!(system_idle().is_ok());
    }
}
