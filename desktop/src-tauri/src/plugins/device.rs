//! 这台电脑叫什么：登录和建连时上报给服务端，本人和管理员在终端列表里靠它认出是哪一台（docs/api/http/auth.md「登录」）。

/// 计算机名；取不到时报错，前端就不报。
#[tauri::command]
pub fn device_name() -> Result<String, String> {
    std::env::var("COMPUTERNAME").ok().filter(|n| !n.trim().is_empty()).ok_or_else(|| "没有取到计算机名".into())
}

#[cfg(test)]
mod tests {
    #[cfg(windows)]
    #[test]
    fn 取得到计算机名() {
        assert!(!super::device_name().unwrap().is_empty());
    }
}
