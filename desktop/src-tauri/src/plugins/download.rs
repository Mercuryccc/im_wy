//! 桌面端下载（「文件与截图 · 截图、标注与桌面端文件集成」）：下载时选择保存位置。
//!
//! 流程：前端用 save_dialog 让用户选好保存位置 → 申请一次性下载票据 → download_expect 登记“票据 → 保存路径”
//! → 用票据地址触发 WebView 下载。主窗口的 on_download 按票据把文件写到选好的路径（不弹 WebView2 自己的下载条），
//! 下载结束发 download://finished 事件，前端据此显示“已下载到本机 · 打开所在文件夹”。
//! 下载由 WebView2 完成（大文件不经过前端内存），没有进度（见合并请求的待确认）。

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::sync::Mutex;

use serde::Serialize;
use tauri::webview::DownloadEvent;
use tauri::{AppHandle, Emitter, Manager, Runtime, Url, Webview};

pub const FINISHED_EVENT: &str = "download://finished";
/// 默认保存位置：系统“下载”文件夹下的这个子文件夹（原型写的是 D:\IM 文件，不是每台机器都有 D 盘）。
const DEFAULT_FOLDER: &str = "IM 文件";

/// 等待开始的下载：票据 → 用户选的保存路径。
#[derive(Default)]
pub struct PendingDownloads(Mutex<HashMap<String, PathBuf>>);

#[derive(Clone, Serialize)]
pub struct Finished {
    /// 与 download_expect 时相同的键（票据），前端靠它对上是哪次下载
    pub key: String,
    pub path: Option<String>,
    pub success: bool,
}

/// 下载地址里的一次性票据；没有票据时用整个地址。
pub fn key_of(url: &Url) -> String {
    url.query_pairs()
        .find(|(k, _)| k == "ticket")
        .map(|(_, v)| v.into_owned())
        .unwrap_or_else(|| url.as_str().to_owned())
}

/// 主窗口的下载回调：登记过的下载写到选好的路径；其他下载（不经过“下载”按钮的）照 WebView 默认位置保存。
pub fn on_download<R: Runtime>(webview: Webview<R>, event: DownloadEvent<'_>) -> bool {
    match event {
        DownloadEvent::Requested { url, destination } => {
            let state = webview.state::<PendingDownloads>();
            let picked = state.0.lock().ok().and_then(|mut m| m.remove(&key_of(&url)));
            if let Some(path) = picked {
                *destination = path;
            }
            true
        }
        DownloadEvent::Finished { url, path, success } => {
            let payload = Finished {
                key: key_of(&url),
                path: path.map(|p| p.to_string_lossy().into_owned()),
                success,
            };
            let _ = webview.emit(FINISHED_EVENT, payload);
            true
        }
        _ => true,
    }
}

pub fn default_dir(downloads: &Path) -> PathBuf {
    downloads.join(DEFAULT_FOLDER)
}

#[tauri::command]
pub fn default_save_dir(app: AppHandle) -> Result<String, String> {
    let downloads = app
        .path()
        .download_dir()
        .map_err(|e| format!("找不到“下载”文件夹：{e}"))?;
    Ok(default_dir(&downloads).to_string_lossy().into_owned())
}

/// 登记一次下载：之后 WebView 下载这个地址时写到 path。
#[tauri::command]
pub fn download_expect(state: tauri::State<'_, PendingDownloads>, url: String, path: String) -> Result<(), String> {
    let url = Url::parse(&url).map_err(|e| format!("下载地址不对：{e}"))?;
    state
        .0
        .lock()
        .map_err(|e| e.to_string())?
        .insert(key_of(&url), PathBuf::from(path));
    Ok(())
}

/// “另存为”对话框：起始位置是 dir（不存在时先建好），文件名预填 name。取消时返回 None。
#[tauri::command]
pub async fn save_dialog(window: tauri::WebviewWindow, name: String, dir: Option<String>) -> Result<Option<String>, String> {
    #[cfg(windows)]
    {
        let owner = window.hwnd().map_err(|e| e.to_string())?.0 as isize;
        tauri::async_runtime::spawn_blocking(move || dialog::save_file(owner, &name, dir.as_deref()))
            .await
            .map_err(|e| e.to_string())?
    }
    #[cfg(not(windows))]
    {
        let _ = (window, name, dir);
        Err("只支持 Windows".into())
    }
}

/// 选文件夹（设置里的“文件默认保存位置 · 更改”）。取消时返回 None。
#[tauri::command]
pub async fn pick_folder(window: tauri::WebviewWindow, start: Option<String>) -> Result<Option<String>, String> {
    #[cfg(windows)]
    {
        let owner = window.hwnd().map_err(|e| e.to_string())?.0 as isize;
        tauri::async_runtime::spawn_blocking(move || dialog::pick_folder(owner, start.as_deref()))
            .await
            .map_err(|e| e.to_string())?
    }
    #[cfg(not(windows))]
    {
        let _ = (window, start);
        Err("只支持 Windows".into())
    }
}

/// 打开所在文件夹并选中这个文件；文件已被移动或删除时报错，由前端提示。
#[tauri::command]
pub async fn reveal_path(path: String) -> Result<(), String> {
    #[cfg(windows)]
    {
        tauri::async_runtime::spawn_blocking(move || dialog::reveal(Path::new(&path)))
            .await
            .map_err(|e| e.to_string())?
    }
    #[cfg(not(windows))]
    {
        let _ = path;
        Err("只支持 Windows".into())
    }
}

#[cfg(windows)]
mod dialog {
    use std::path::Path;

    use windows::core::{w, HSTRING};
    use windows::Win32::Foundation::HWND;
    use windows::Win32::System::Com::{CoCreateInstance, CLSCTX_INPROC_SERVER};
    use windows::Win32::UI::Shell::{
        FileOpenDialog, FileSaveDialog, IFileDialog, IFileOpenDialog, IFileSaveDialog, IShellItem, ILCreateFromPathW,
        ILFree, SHCreateItemFromParsingName, SHOpenFolderAndSelectItems, FOS_FORCEFILESYSTEM, FOS_NOCHANGEDIR,
        FOS_OVERWRITEPROMPT, FOS_PATHMUSTEXIST, FOS_PICKFOLDERS,
    };

    use crate::plugins::files::dialog::{is_cancel, item_path, with_com};

    /// 对话框的起始文件夹；文件夹不存在或打不开就不设（对话框用上次的位置）。
    unsafe fn start_in(dlg: &IFileDialog, dir: Option<&str>) {
        let Some(dir) = dir.filter(|d| !d.is_empty()) else { return };
        let _ = std::fs::create_dir_all(dir);
        if let Ok(item) = SHCreateItemFromParsingName::<_, _, IShellItem>(&HSTRING::from(dir), None) {
            let _ = dlg.SetFolder(&item);
        }
    }

    /// 显示对话框并取结果；用户取消时为 None。
    unsafe fn show(dlg: &IFileDialog, owner: isize) -> windows::core::Result<Option<String>> {
        if let Err(e) = dlg.Show(Some(HWND(owner as *mut _))) {
            return if is_cancel(&e) { Ok(None) } else { Err(e) };
        }
        Ok(Some(item_path(&dlg.GetResult()?)?))
    }

    pub fn save_file(owner: isize, name: &str, dir: Option<&str>) -> Result<Option<String>, String> {
        with_com(|| unsafe {
            let dlg: IFileSaveDialog = CoCreateInstance(&FileSaveDialog, None, CLSCTX_INPROC_SERVER)?;
            let opts = dlg.GetOptions()?;
            dlg.SetOptions(opts | FOS_OVERWRITEPROMPT | FOS_PATHMUSTEXIST | FOS_FORCEFILESYSTEM | FOS_NOCHANGEDIR)?;
            dlg.SetTitle(w!("保存文件"))?;
            dlg.SetFileName(&HSTRING::from(name))?;
            start_in(&dlg, dir);
            show(&dlg, owner)
        })
        .map_err(|e| format!("打开保存对话框失败：{e}"))
    }

    pub fn pick_folder(owner: isize, start: Option<&str>) -> Result<Option<String>, String> {
        with_com(|| unsafe {
            let dlg: IFileOpenDialog = CoCreateInstance(&FileOpenDialog, None, CLSCTX_INPROC_SERVER)?;
            let opts = dlg.GetOptions()?;
            dlg.SetOptions(opts | FOS_PICKFOLDERS | FOS_PATHMUSTEXIST | FOS_FORCEFILESYSTEM | FOS_NOCHANGEDIR)?;
            dlg.SetTitle(w!("选择文件默认保存位置"))?;
            start_in(&dlg, start);
            show(&dlg, owner)
        })
        .map_err(|e| format!("打开选择文件夹对话框失败：{e}"))
    }

    pub fn reveal(path: &Path) -> Result<(), String> {
        if !path.exists() {
            return Err("文件已被移动或删除".into());
        }
        with_com(|| unsafe {
            let pidl = ILCreateFromPathW(&HSTRING::from(path));
            if pidl.is_null() {
                return Err(windows::core::Error::from_thread());
            }
            let result = SHOpenFolderAndSelectItems(pidl, None, 0);
            ILFree(Some(pidl as *const _));
            result
        })
        .map_err(|e| format!("打开所在文件夹失败：{e}"))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn key_is_ticket_when_present() {
        let url = Url::parse("https://im.example:8443/api/v1/files/42/download?ticket=dt_abc%2B1").unwrap();
        assert_eq!(key_of(&url), "dt_abc+1");
        let plain = Url::parse("https://im.example/a.txt").unwrap();
        assert_eq!(key_of(&plain), "https://im.example/a.txt");
    }

    #[test]
    fn default_dir_is_under_downloads() {
        let d = default_dir(Path::new("C:\\Users\\a\\Downloads"));
        assert!(d.ends_with("IM 文件"));
        assert!(d.starts_with("C:\\Users\\a\\Downloads"));
    }
}
