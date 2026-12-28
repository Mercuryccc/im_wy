//! 桌面端文件集成（「文件与截图 · 截图、标注与桌面端文件集成」）：按本机路径上传。
//!
//! 网页拿不到本机路径，客户端重启后没法重新打开文件接着传。桌面端改由这里按路径操作：
//! - file_stat / file_read：上传引擎按区段读文件，file_read 直接返回二进制（不经过 JSON）；
//! - file_hash：整文件 SHA-256 在 Rust 里流式计算，进度经 Channel 推给前端，可取消（file_hash_cancel）；
//! - pick_files：系统的“选择文件”对话框（可多选），返回本机路径。

use std::collections::HashMap;
use std::fs::File;
use std::io::{ErrorKind, Read, Seek, SeekFrom};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant, UNIX_EPOCH};

use serde::Serialize;
use sha2::{Digest, Sha256};
use tauri::ipc::{Channel, Response};
use tauri::AppHandle;

use super::store::vault_of;

/// 一次最多读 64 MB（上传分片和发图片前取宽高都远小于这个数）。
const MAX_READ: u64 = 64 * 1024 * 1024;
/// 校验值进度最多每 200 毫秒推一次。
const PROGRESS_EVERY: Duration = Duration::from_millis(200);
const CANCELLED: &str = "已取消";

#[derive(Debug, Serialize)]
pub struct PathStat {
    pub name: String,
    pub size: u64,
    /// 修改时间（毫秒）；取不到时为 0。重启后续传时用来判断文件有没有被改过
    pub modified: u64,
    /// 是文件夹（拖进窗口的可能是文件夹，不能直接发送）
    pub dir: bool,
}

pub fn stat(path: &Path) -> Result<PathStat, String> {
    let meta = std::fs::metadata(path).map_err(|e| format!("读不到这个文件：{e}"))?;
    let name = path
        .file_name()
        .map(|n| n.to_string_lossy().into_owned())
        .unwrap_or_default();
    let modified = meta
        .modified()
        .ok()
        .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0);
    Ok(PathStat {
        name,
        size: meta.len(),
        modified,
        dir: meta.is_dir(),
    })
}

pub fn read_range(path: &Path, start: u64, end: u64) -> Result<Vec<u8>, String> {
    read_at(File::open(path).map_err(|e| format!("打不开文件：{e}"))?, start, end)
}

/// 读 [start, end) 区段；读到的比要的少说明文件变短了（被改过），按错误处理。
pub fn read_at(mut f: impl Read + Seek, start: u64, end: u64) -> Result<Vec<u8>, String> {
    if end < start || end - start > MAX_READ {
        return Err("读取范围不对".into());
    }
    f.seek(SeekFrom::Start(start))
        .map_err(|e| format!("读文件失败：{e}"))?;
    let len = end - start;
    let mut buf = Vec::with_capacity(len as usize);
    f.take(len)
        .read_to_end(&mut buf)
        .map_err(|e| format!("读文件失败：{e}"))?;
    if buf.len() as u64 != len {
        return Err("文件变短了，可能已被改动".into());
    }
    Ok(buf)
}

/// 流式计算整文件 SHA-256（小写十六进制，与前端 @im/core 的结果相同）。
/// 位置上已经有别的文件时换的名字：“周报 (2).docx”，从 2 往后找没有用过的。
pub fn numbered(path: &Path) -> PathBuf {
    let text = |s: Option<&std::ffi::OsStr>| s.unwrap_or_default().to_string_lossy().into_owned();
    let (stem, ext) = (text(path.file_stem()), path.extension().map_or(String::new(), |e| format!(".{}", e.to_string_lossy())));
    (2..).map(|n| path.with_file_name(format!("{stem} ({n}){ext}"))).find(|p| !p.exists()).unwrap_or_else(|| path.into())
}

pub fn hash_file(path: &Path, cancel: &AtomicBool, progress: impl FnMut(u64)) -> Result<String, String> {
    hash_from(File::open(path).map_err(|e| format!("打不开文件：{e}"))?, cancel, progress)
}

pub fn hash_from(mut f: impl Read, cancel: &AtomicBool, mut progress: impl FnMut(u64)) -> Result<String, String> {
    let mut hasher = Sha256::new();
    let mut buf = vec![0u8; 1 << 20];
    let mut done = 0u64;
    let mut last = Instant::now();
    loop {
        if cancel.load(Ordering::Relaxed) {
            return Err(CANCELLED.into());
        }
        let n = match f.read(&mut buf) {
            Ok(0) => break,
            Ok(n) => n,
            Err(e) if e.kind() == ErrorKind::Interrupted => continue,
            Err(e) => return Err(format!("读文件失败：{e}")),
        };
        hasher.update(&buf[..n]);
        done += n as u64;
        if last.elapsed() >= PROGRESS_EVERY {
            progress(done);
            last = Instant::now();
        }
    }
    progress(done);
    Ok(hasher
        .finalize()
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect())
}

/// 正在计算的校验值任务：任务号 → 取消标记。
#[derive(Default, Clone)]
pub struct HashJobs(Arc<Mutex<HashMap<String, Arc<AtomicBool>>>>);

#[tauri::command]
pub fn file_stat(app: AppHandle, path: String) -> Result<PathStat, String> {
    let path = Path::new(&path);
    let mut out = stat(path)?;
    if let Some(vault) = vault_of(&app, path)? {
        out.size = vault.read(path)?.size;
    }
    Ok(out)
}

#[tauri::command]
pub async fn file_read(app: AppHandle, path: String, start: u64, end: u64) -> Result<Response, String> {
    let read = move || {
        let path = Path::new(&path);
        match vault_of(&app, path)? {
            Some(vault) => read_at(vault.read(path)?, start, end),
            None => read_range(path, start, end),
        }
    };
    tauri::async_runtime::spawn_blocking(read)
        .await
        .map_err(|e| e.to_string())?
        .map(Response::new)
}

#[tauri::command]
pub async fn file_hash(
    app: AppHandle,
    jobs: tauri::State<'_, HashJobs>,
    path: String,
    job: String,
    on_progress: Channel<u64>,
) -> Result<String, String> {
    let jobs = jobs.inner().clone();
    let cancel = Arc::new(AtomicBool::new(false));
    jobs.0
        .lock()
        .map_err(|e| e.to_string())?
        .insert(job.clone(), cancel.clone());
    let result = tauri::async_runtime::spawn_blocking(move || {
        let path = Path::new(&path);
        let report = |done| {
            let _ = on_progress.send(done);
        };
        match vault_of(&app, path)? {
            Some(vault) => hash_from(vault.read(path)?, &cancel, report),
            None => hash_file(path, &cancel, report),
        }
    })
    .await
    .map_err(|e| e.to_string());
    if let Ok(mut map) = jobs.0.lock() {
        map.remove(&job);
    }
    result?
}

#[tauri::command]
pub fn file_hash_cancel(jobs: tauri::State<'_, HashJobs>, job: String) {
    if let Ok(map) = jobs.0.lock() {
        if let Some(flag) = map.get(&job) {
            flag.store(true, Ordering::Relaxed);
        }
    }
}

/// 系统的“选择文件”对话框（可多选）；取消时返回空数组。
#[tauri::command]
pub async fn pick_files(window: tauri::WebviewWindow) -> Result<Vec<String>, String> {
    #[cfg(windows)]
    {
        // HWND 里是裸指针、不能跨线程传，按整数传给对话框线程
        let owner = window.hwnd().map_err(|e| e.to_string())?.0 as isize;
        tauri::async_runtime::spawn_blocking(move || dialog::open_files(owner))
            .await
            .map_err(|e| e.to_string())?
    }
    #[cfg(not(windows))]
    {
        let _ = window;
        Err("只支持 Windows".into())
    }
}

/// 系统文件对话框（Common Item Dialog）。在单独的线程里初始化 COM、以主窗口为所有者模态显示。
#[cfg(windows)]
pub mod dialog {
    use windows::core::{w, HRESULT, PWSTR};
    use windows::Win32::Foundation::{ERROR_CANCELLED, HWND};
    use windows::Win32::System::Com::{
        CoCreateInstance, CoInitializeEx, CoTaskMemFree, CoUninitialize, CLSCTX_INPROC_SERVER,
        COINIT_APARTMENTTHREADED, COINIT_DISABLE_OLE1DDE,
    };
    use windows::Win32::UI::Shell::{
        FileOpenDialog, IFileOpenDialog, IShellItem, FOS_ALLOWMULTISELECT, FOS_FILEMUSTEXIST,
        FOS_FORCEFILESYSTEM, FOS_NOCHANGEDIR, FOS_PATHMUSTEXIST, SIGDN_FILESYSPATH,
    };

    /// 在当前线程初始化 COM 后执行 f，结束时配对释放。
    pub(crate) fn with_com<T>(f: impl FnOnce() -> windows::core::Result<T>) -> windows::core::Result<T> {
        let init = unsafe { CoInitializeEx(None, COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE) };
        let result = f();
        if init.is_ok() {
            unsafe { CoUninitialize() };
        }
        result
    }

    /// 用户点了取消：对话框返回 ERROR_CANCELLED。
    pub(crate) fn is_cancel(e: &windows::core::Error) -> bool {
        e.code() == HRESULT::from_win32(ERROR_CANCELLED.0)
    }

    pub(crate) fn item_path(item: &IShellItem) -> windows::core::Result<String> {
        unsafe {
            let p: PWSTR = item.GetDisplayName(SIGDN_FILESYSPATH)?;
            let s = String::from_utf16_lossy(p.as_wide());
            CoTaskMemFree(Some(p.0 as *const _));
            Ok(s)
        }
    }

    pub fn open_files(owner: isize) -> Result<Vec<String>, String> {
        let result = with_com(|| unsafe {
            let dlg: IFileOpenDialog = CoCreateInstance(&FileOpenDialog, None, CLSCTX_INPROC_SERVER)?;
            let opts = dlg.GetOptions()?;
            dlg.SetOptions(
                opts | FOS_ALLOWMULTISELECT
                    | FOS_FILEMUSTEXIST
                    | FOS_PATHMUSTEXIST
                    | FOS_FORCEFILESYSTEM
                    | FOS_NOCHANGEDIR,
            )?;
            dlg.SetTitle(w!("选择要发送的文件"))?;
            if let Err(e) = dlg.Show(Some(HWND(owner as *mut _))) {
                return if is_cancel(&e) { Ok(Vec::new()) } else { Err(e) };
            }
            let items = dlg.GetResults()?;
            let mut out = Vec::new();
            for i in 0..items.GetCount()? {
                out.push(item_path(&items.GetItemAt(i)?)?);
            }
            Ok(out)
        });
        result.map_err(|e| format!("打开选择文件对话框失败：{e}"))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;

    fn temp_file(name: &str, data: &[u8]) -> std::path::PathBuf {
        let dir = std::env::temp_dir().join(format!("im-desktop-files-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join(name);
        std::fs::File::create(&path).unwrap().write_all(data).unwrap();
        path
    }

    #[test]
    fn stat_reads_size_and_name() {
        let path = temp_file("统计.bin", b"hello");
        let s = stat(&path).unwrap();
        assert_eq!(s.name, "统计.bin");
        assert_eq!(s.size, 5);
        assert!(!s.dir);
        assert!(s.modified > 0);
        assert!(stat(path.parent().unwrap()).unwrap().dir);
    }

    #[test]
    fn read_range_exact_and_short() {
        let path = temp_file("range.bin", b"0123456789");
        assert_eq!(read_range(&path, 2, 6).unwrap(), b"2345");
        assert_eq!(read_range(&path, 0, 0).unwrap(), b"");
        // 文件比要读的短：说明被改过
        assert!(read_range(&path, 8, 12).is_err());
        assert!(read_range(&path, 6, 2).is_err());
        assert!(read_range(&path, 0, MAX_READ + 1).is_err());
    }

    #[test]
    fn hash_matches_known_digest_and_reports_progress() {
        let path = temp_file("abc.txt", b"abc");
        let cancel = AtomicBool::new(false);
        let mut last = 0;
        let hex = hash_file(&path, &cancel, |d| last = d).unwrap();
        assert_eq!(hex, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
        assert_eq!(last, 3);
    }

    #[test]
    fn hash_stops_when_cancelled() {
        let path = temp_file("cancel.bin", &[7u8; 4096]);
        let cancel = AtomicBool::new(true);
        assert_eq!(hash_file(&path, &cancel, |_| {}).unwrap_err(), CANCELLED);
    }
}
