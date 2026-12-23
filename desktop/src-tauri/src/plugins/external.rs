//! 用系统默认浏览器打开网址（「工作台 · 工作台页」，docs/api/http/workbench.md「免密打开的流程」）。
//!
//! Tauri 没有设置新窗口处理函数时会拦下全部新窗口请求，页面里的 window.open 和 target=_blank 都没有反应，
//! 所以打开外部地址要经过这里。没有用 opener、shell 插件，也没有放开它们的权限：这里只能打开网址。
//!
//! 地址里可能有一次性登录码：不写日志，错误信息里也不带地址。

use tauri::{Url, Webview};

/// 地址最长多少个字符（系统打开网址的上限是 2083）。
pub const MAX_LEN: usize = 2048;

/// 校验地址，返回解析后重新生成的地址；交给系统的只能是它，不能是前端传来的原文。
/// 只收 http、https；其他协议、本地路径、UNC 路径、带用户名口令的、有控制字符的、过长的都拒绝。
pub fn checked(raw: &str) -> Result<String, String> {
    // 解析器会悄悄去掉换行和制表符，所以先查原文
    if raw.chars().any(char::is_control) {
        return Err("地址里有不能用的字符".into());
    }
    if raw.len() > MAX_LEN {
        return Err("地址太长".into());
    }
    let url = Url::parse(raw).map_err(|_| "地址不正确")?;
    if !matches!(url.scheme(), "http" | "https") {
        return Err("只能打开 http 或 https 地址".into());
    }
    if url.host_str().unwrap_or_default().is_empty() {
        return Err("地址里没有主机名".into());
    }
    if !url.username().is_empty() || url.password().is_some() {
        return Err("地址里不能带用户名和口令".into());
    }
    let url = String::from(url);
    // 中文等字符转码后会变长
    if url.len() > MAX_LEN {
        return Err("地址太长".into());
    }
    Ok(url)
}

/// 只有主窗口能打开：截图遮罩、托盘菜单和提醒窗口用不到。
/// 应用自己的命令没有逐条的能力配置（要配就得把全部命令都列上），所以和本地库一样在命令里检查。
pub fn allowed(label: &str) -> bool {
    label == "main"
}

#[tauri::command]
pub async fn open_external(webview: Webview, url: String) -> Result<(), String> {
    if !allowed(webview.label()) {
        return Err("只有主窗口能打开网址".into());
    }
    let url = checked(&url)?;
    #[cfg(windows)]
    {
        tauri::async_runtime::spawn_blocking(move || open(&url))
            .await
            .map_err(|_| "没能打开系统的默认浏览器")?
    }
    #[cfg(not(windows))]
    {
        let _ = url;
        Err("只支持 Windows".into())
    }
}

#[cfg(windows)]
fn open(url: &str) -> Result<(), String> {
    use windows::core::{w, HSTRING, PCWSTR};
    use windows::Win32::UI::Shell::{ShellExecuteExW, SEE_MASK_FLAG_NO_UI, SEE_MASK_NOASYNC, SHELLEXECUTEINFOW};
    use windows::Win32::UI::WindowsAndMessaging::SW_SHOWNORMAL;

    use super::files::dialog::with_com;

    with_com(|| {
        let file = HSTRING::from(url);
        let mut info = SHELLEXECUTEINFOW {
            cbSize: std::mem::size_of::<SHELLEXECUTEINFOW>() as u32,
            // NOASYNC：这个线程没有消息循环，要等系统处理完再返回；NO_UI：失败时不弹系统的对话框（里面会有地址）
            fMask: SEE_MASK_NOASYNC | SEE_MASK_FLAG_NO_UI,
            lpVerb: w!("open"),
            lpFile: PCWSTR(file.as_ptr()),
            nShow: SW_SHOWNORMAL.0,
            ..Default::default()
        };
        unsafe { ShellExecuteExW(&mut info) }
    })
    .map_err(|_| "没能打开系统的默认浏览器".to_string())
}
