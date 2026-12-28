//! 桌面端下载的临时文件：中断后接着下，下完核对了再改成用户选的名字。
//!
//! 内容由前端的下载引擎（@im/core 的 DownloadManager）从服务器取，一段一段交给这里写：
//! download_open 返回已经写下多少 → download_write 接着写 → download_finish 核对大小和 SHA-256 后改名。
//! 临时文件和要保存的文件放在一起，名字里带校验值的前 8 位：重启后、再选同一个位置时认得出是同一份内容。

use std::fs::{File, OpenOptions};
use std::io::{ErrorKind, Seek, SeekFrom, Write};
use std::path::{Path, PathBuf};
use std::sync::atomic::AtomicBool;
use std::time::Duration;

use serde::Deserialize;
use tauri::ipc::{InvokeBody, Request};

use super::files::hash_file;

/// 临时文件的路径。名字太长时截短：加上后缀不能超过文件系统的 255 个字符。
pub fn part_path(path: &Path, sha256: &str) -> Result<PathBuf, String> {
    if sha256.len() != 64 || !sha256.bytes().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f')) {
        return Err("校验值不对".into());
    }
    let name = path.file_name().ok_or("保存位置不对")?.to_string_lossy();
    let name: String = name.chars().take(110).collect();
    Ok(path.with_file_name(format!("{name}.{}.part", &sha256[..8])))
}

fn io_err(what: &str, e: std::io::Error) -> String {
    match (e.kind(), e.raw_os_error()) {
        (_, Some(39 | 112)) => "磁盘空间不够，清出空间后再重试".into(),
        (ErrorKind::PermissionDenied, _) => format!("{what}：没有权限写这个文件夹，或文件正被别的程序使用"),
        (ErrorKind::NotFound, _) => format!("{what}：保存的文件夹或临时文件不在了"),
        _ => format!("{what}：{e}"),
    }
}

/// 建好临时文件（已经有就接着用），返回已经写下多少字节。比整个文件还大的不能用，清空重来。
pub fn open(path: &Path, sha256: &str, size: u64) -> Result<u64, String> {
    let err = |e| io_err("不能保存到这里", e);
    let f = OpenOptions::new().create(true).write(true).truncate(false).open(part_path(path, sha256)?).map_err(err)?;
    let have = f.metadata().map_err(err)?.len();
    if have <= size {
        return Ok(have);
    }
    f.set_len(0).map_err(err)?;
    Ok(0)
}

/// 从 offset 写一段。没写完整的退回原来的长度，之后还能从这里接着写。
pub fn write(path: &Path, sha256: &str, offset: u64, data: &[u8]) -> Result<(), String> {
    let err = |e| io_err("写文件失败", e);
    let mut f = OpenOptions::new().write(true).open(part_path(path, sha256)?).map_err(err)?;
    if f.metadata().map_err(err)?.len() < offset {
        return Err("临时文件被改动过，请重试".into());
    }
    let result = f
        .set_len(offset)
        .and_then(|_| f.seek(SeekFrom::Start(offset)))
        .and_then(|_| f.write_all(data));
    result.map_err(|e| {
        let _ = f.set_len(offset);
        err(e)
    })
}

/// 核对大小和 SHA-256，都对才改成用户选的名字（同名的在“另存为”里已经问过，直接换掉）。
/// 内容不对时删掉临时文件，返回 false。
pub fn finish(path: &Path, sha256: &str, size: u64) -> Result<bool, String> {
    let part = part_path(path, sha256)?;
    let err = |e| io_err("保存文件失败", e);
    let f = OpenOptions::new().write(true).open(&part).map_err(err)?;
    f.sync_all().map_err(err)?; // 改名以后断电，不能只剩一个空文件
    let len = f.metadata().map_err(err)?.len();
    drop(f);
    if len != size || hash_file(&part, &AtomicBool::new(false), |_| {})? != sha256 {
        std::fs::remove_file(&part).map_err(err)?;
        return Ok(false);
    }
    mark_downloaded(&part);
    // 杀毒软件常常正在看刚写完的文件，等一下再改
    let mut tries = 0;
    while let Err(e) = std::fs::rename(&part, path) {
        tries += 1;
        if tries == 5 {
            return Err(io_err("保存文件失败", e));
        }
        std::thread::sleep(Duration::from_millis(200));
    }
    Ok(true)
}

/// 标上“来自网络”：双击程序、打开文档时 Windows 会先提醒，和浏览器下载的一样。FAT32 的 U 盘记不下，不管。
fn mark_downloaded(path: &Path) {
    if cfg!(windows) {
        let mut stream = path.as_os_str().to_owned();
        stream.push(":Zone.Identifier");
        let _ = File::create(stream).and_then(|mut f| f.write_all(b"[ZoneTransfer]\r\nZoneId=3\r\n"));
    }
}

pub fn discard(path: &Path, sha256: &str) -> Result<(), String> {
    match std::fs::remove_file(part_path(path, sha256)?) {
        Err(e) if e.kind() != ErrorKind::NotFound => Err(io_err("删除临时文件失败", e)),
        _ => Ok(()),
    }
}

#[derive(Debug, Deserialize, PartialEq)]
pub struct WriteHead {
    pub path: PathBuf,
    pub sha256: String,
    pub offset: u64,
}

/// download_write 的参数是原始字节：4 字节头的长度（小端）、JSON 头、内容。
pub fn split_head(body: &[u8]) -> Option<(WriteHead, &[u8])> {
    let (len, rest) = body.split_first_chunk::<4>()?;
    let (head, data) = rest.split_at_checked(u32::from_le_bytes(*len) as usize)?;
    Some((serde_json::from_slice(head).ok()?, data))
}

async fn blocking<T: Send + 'static>(f: impl FnOnce() -> Result<T, String> + Send + 'static) -> Result<T, String> {
    tauri::async_runtime::spawn_blocking(f).await.map_err(|e| e.to_string())?
}

#[tauri::command]
pub async fn download_open(path: PathBuf, sha256: String, size: u64) -> Result<u64, String> {
    blocking(move || open(&path, &sha256, size)).await
}

#[tauri::command]
pub async fn download_write(request: Request<'_>) -> Result<(), String> {
    let InvokeBody::Raw(body) = request.body() else { return Err("要的是原始字节".into()) };
    let body = body.clone();
    blocking(move || {
        let (head, data) = split_head(&body).ok_or("内容不对")?;
        write(&head.path, &head.sha256, head.offset, data)
    })
    .await
}

#[tauri::command]
pub async fn download_finish(path: PathBuf, sha256: String, size: u64) -> Result<bool, String> {
    blocking(move || finish(&path, &sha256, size)).await
}

#[tauri::command]
pub async fn download_discard(path: PathBuf, sha256: String) -> Result<(), String> {
    blocking(move || discard(&path, &sha256)).await
}
