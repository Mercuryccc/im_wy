//! 开机自启（「托盘常驻、通知与开机自启」）：写当前用户的启动项
//! （HKCU\Software\Microsoft\Windows\CurrentVersion\Run），不用管理员权限，不引入新的包。
//!
//! 启动项的命令行带 `--autostart`：开机启动时主窗口不显示，只在托盘里。
//! 默认不开，用户在个人设置「通用」里打开后才写。

/// 当前用户的启动项。
pub const RUN_KEY: &str = r"Software\Microsoft\Windows\CurrentVersion\Run";
/// 启动项的名称（与安装包的产品名一致）。
pub const VALUE_NAME: &str = "IMWorkbench";
/// 开机启动时带的参数。
pub const FLAG: &str = "--autostart";

/// 这次是不是开机自动启动的（命令行带 `--autostart`）。
pub fn launched_at_boot() -> bool {
    std::env::args().skip(1).any(|a| a == FLAG)
}

/// 启动项的命令行：程序路径加引号（路径里可能有空格），后面跟 `--autostart`。
pub fn command_line(exe: &std::path::Path) -> String {
    format!("\"{}\" {FLAG}", exe.display())
}

/// 已有的启动项是不是指向这个程序（路径不分大小写）；换了安装位置后旧的启动项算没开。
pub fn points_to(value: &str, exe: &std::path::Path) -> bool {
    let path = match value.trim().strip_prefix('"') {
        Some(rest) => rest.split('"').next().unwrap_or(""),
        None => value.split_whitespace().next().unwrap_or(""),
    };
    path.eq_ignore_ascii_case(&exe.display().to_string())
}

#[cfg(windows)]
mod reg {
    use windows::core::HSTRING;
    use windows::Win32::Foundation::{ERROR_FILE_NOT_FOUND, ERROR_SUCCESS};
    use windows::Win32::System::Registry::{
        RegDeleteKeyValueW, RegGetValueW, RegSetKeyValueW, HKEY, HKEY_CURRENT_USER, HKEY_LOCAL_MACHINE, REG_SZ, RRF_RT_REG_SZ,
    };

    /// 读当前用户的字符串值；没有这个值时是 None。
    pub fn get(key: &str, name: &str) -> Result<Option<String>, String> {
        read(HKEY_CURRENT_USER, key, name)
    }

    /// 读本机的字符串值（安装包写的）。
    pub fn get_machine(key: &str, name: &str) -> Result<Option<String>, String> {
        read(HKEY_LOCAL_MACHINE, key, name)
    }

    fn read(root: HKEY, key: &str, name: &str) -> Result<Option<String>, String> {
        let (key, name) = (HSTRING::from(key), HSTRING::from(name));
        let mut len = 0u32;
        // SAFETY: 先只取长度，再按长度分配缓冲区读出；字符串参数在调用期间有效
        let r = unsafe { RegGetValueW(root, &key, &name, RRF_RT_REG_SZ, None, None, Some(&mut len)) };
        if r == ERROR_FILE_NOT_FOUND {
            return Ok(None);
        }
        if r != ERROR_SUCCESS {
            return Err(format!("读注册表失败（{}）", r.0));
        }
        let mut buf = vec![0u16; (len as usize).div_ceil(2)];
        // SAFETY: buf 的字节数不小于 len
        let r = unsafe {
            RegGetValueW(root, &key, &name, RRF_RT_REG_SZ, None, Some(buf.as_mut_ptr().cast()), Some(&mut len))
        };
        if r != ERROR_SUCCESS {
            return Err(format!("读注册表失败（{}）", r.0));
        }
        let end = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
        Ok(Some(String::from_utf16_lossy(&buf[..end])))
    }

    pub fn set(key: &str, name: &str, value: &str) -> Result<(), String> {
        let data: Vec<u16> = value.encode_utf16().chain([0]).collect();
        // SAFETY: data 以 0 结尾，字节数按 u16 计算
        let r = unsafe {
            RegSetKeyValueW(
                HKEY_CURRENT_USER,
                &HSTRING::from(key),
                &HSTRING::from(name),
                REG_SZ.0,
                Some(data.as_ptr().cast()),
                (data.len() * 2) as u32,
            )
        };
        if r == ERROR_SUCCESS {
            Ok(())
        } else {
            Err(format!("写启动项失败（{}）", r.0))
        }
    }

    pub fn delete(key: &str, name: &str) -> Result<(), String> {
        // SAFETY: 字符串参数在调用期间有效
        let r = unsafe { RegDeleteKeyValueW(HKEY_CURRENT_USER, &HSTRING::from(key), &HSTRING::from(name)) };
        if r == ERROR_SUCCESS || r == ERROR_FILE_NOT_FOUND {
            Ok(())
        } else {
            Err(format!("删启动项失败（{}）", r.0))
        }
    }
}

#[cfg(windows)]
pub use reg::{delete, get, get_machine, set};

fn exe() -> Result<std::path::PathBuf, String> {
    std::env::current_exe().map_err(|e| format!("找不到程序路径：{e}"))
}

/// 是否已开机自启（启动项存在且指向这个程序）。
#[tauri::command]
pub fn autostart_get() -> Result<bool, String> {
    #[cfg(windows)]
    {
        Ok(get(RUN_KEY, VALUE_NAME)?.is_some_and(|v| points_to(&v, &exe().unwrap_or_default())))
    }
    #[cfg(not(windows))]
    {
        Ok(false)
    }
}

/// 打开或关闭开机自启。
#[tauri::command]
pub fn autostart_set(on: bool) -> Result<(), String> {
    #[cfg(windows)]
    {
        if on {
            set(RUN_KEY, VALUE_NAME, &command_line(&exe()?))
        } else {
            delete(RUN_KEY, VALUE_NAME)
        }
    }
    #[cfg(not(windows))]
    {
        let _ = on;
        Err("只有 Windows 桌面端能设置开机自启".into())
    }
}
