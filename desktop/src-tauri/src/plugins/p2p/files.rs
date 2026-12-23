//! 直连传文件（docs/design/降级状态机.md §7）：接收方按 512 KB 一块块来取，写到 `<保存位置>.<消息 ID>.part`，断了从它的长度接着取；
//! 取完算 SHA-256，和消息里的一致才改名。内容不经过界面，界面只决定给不给、存到哪里。

use std::path::{Path, PathBuf};
use std::sync::atomic::AtomicBool;
use std::sync::Arc;

use base64::{engine::general_purpose::STANDARD as B64, Engine};
use serde::Deserialize;
use serde_json::{json, Value};

use super::conn::{Fail, Reply};
use super::der::CertInfo;
use super::node::{Node, Target};
use super::vault::{Part, Vault};
use crate::plugins::files::{hash_file, hash_from, read_at, read_range};

pub const CHUNK: u64 = 512 * 1024;

/// 要取的文件，字段同 link.ts 的 DirectFetch。
#[derive(Debug, Clone, Deserialize)]
pub struct Fetch {
    pub conv_id: i64,
    pub msg_id: String,
    pub size: u64,
    pub sha256: String,
    pub path: String,
}

/// 对方来取一块。
#[derive(Deserialize)]
struct Ask {
    conv_id: i64,
    msg_id: String,
    sha256: String,
    offset: u64,
    length: u64,
}

/// 前端答应给的文件；路径只在本机用，不发给对方。
#[derive(Deserialize)]
struct Local {
    path: String,
    size: u64,
    sha256: String,
}

/// 放在线程池里做读写，不占住收发消息的线程。
async fn blocking<T: Send + 'static>(f: impl FnOnce() -> Result<T, String> + Send + 'static) -> Result<T, String> {
    tokio::task::spawn_blocking(f).await.map_err(|e| e.to_string())?
}

/// 没收完的部分。带上消息 ID：同名的两个文件不会写进同一个。
pub fn part_of(file: &Fetch) -> PathBuf {
    part_path(&file.path, &file.msg_id)
}

fn part_path(path: &str, msg_id: &str) -> PathBuf {
    PathBuf::from(format!("{path}.{msg_id}.part"))
}

fn id_ok(id: &str) -> bool {
    !id.is_empty() && id.chars().all(|c| c.is_ascii_alphanumeric() || c == '-')
}

/// 以后用不上的没收完的部分：换了保存位置，或消息已经存档。只删得了 `<保存位置>.<消息 ID>.part`，本来就没有也算删了。
pub fn discard_part(path: &str, msg_id: &str) -> Result<(), String> {
    if path.is_empty() || !id_ok(msg_id) {
        return Err("参数不对".into());
    }
    match std::fs::remove_file(part_path(path, msg_id)) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(format!("删除没收完的文件失败：{e}")),
        _ => Ok(()),
    }
}

/// 本机写不了：和对方断开不是一回事，再连多少次都没用，让用户换个位置。
fn write_failed(e: String) -> Fail {
    log::warn!("直连收文件：{e}");
    Fail::Code("write_failed".into())
}

/// 收完后存到哪里。开始收之后那里才多出来的文件不是用户同意覆盖的，换个名字：“周报 (2).docx”。
fn free_path(path: &Path, part: &Path) -> PathBuf {
    let newest = |p: &Path| std::fs::metadata(p).ok().and_then(|m| Some(m.modified().ok()?.max(m.created().ok()?)));
    let Ok(start) = std::fs::metadata(part).and_then(|m| m.created()) else { return path.into() };
    if newest(path).is_none_or(|t| t <= start) {
        return path.into();
    }
    let part_name = |s: Option<&std::ffi::OsStr>| s.unwrap_or_default().to_string_lossy().into_owned();
    let (stem, ext) = (part_name(path.file_stem()), path.extension().map_or(String::new(), |e| format!(".{}", e.to_string_lossy())));
    (2..).map(|n| path.with_file_name(format!("{stem} ({n}){ext}"))).find(|p| !p.exists()).unwrap_or_else(|| path.into())
}

impl Node {
    /// 对方来取一块：给不给由前端定，这里只按它给的位置读。
    pub(super) async fn send_chunk(&self, from: &CertInfo, d: Value) -> Reply {
        let ask: Ask = serde_json::from_value(d).map_err(|_| "bad_format")?;
        if ask.length == 0 || ask.length > CHUNK {
            return Err("bad_format".into());
        }
        let about = json!({ "conv_id": ask.conv_id, "msg_id": ask.msg_id });
        let local: Local = serde_json::from_value(self.ask(from, "p2p.file".into(), about, None).await?).map_err(|_| "not_found")?;
        if !local.sha256.eq_ignore_ascii_case(&ask.sha256) {
            return Err("not_found".into());
        }
        if ask.offset >= local.size {
            return Err("bad_format".into());
        }
        let end = local.size.min(ask.offset + ask.length);
        let vault = self.vault(Path::new(&local.path));
        let data = blocking(move || {
            let path = Path::new(&local.path);
            let read = || match vault? {
                Some(v) => {
                    let r = v.read(path)?;
                    if r.size == local.size { read_at(r, ask.offset, end) } else { Err("大小不对".into()) }
                }
                // 大小变了就是被改过；大小没变但内容变了的，对方取完核对校验值时会发现
                None if std::fs::metadata(path).is_ok_and(|m| m.len() == local.size) => read_range(path, ask.offset, end),
                None => Err("大小变了或已移走".into()),
            };
            read().map_err(|e| {
                log::info!("直连取文件：{e}");
                "file_gone".into()
            })
        })
        .await?;
        Ok(json!({ "offset": ask.offset, "data": B64.encode(data) }))
    }

    /// 取文件，返回实际存到的位置。断开时返回普通错误，再调一次就接着取；校验两次都不一致返回 hash_mismatch，
    /// 本机写不了返回 write_failed。
    pub async fn fetch(self: &Arc<Self>, from: &Target, file: &Fetch, progress: impl Fn(u64)) -> Result<String, Fail> {
        // 消息 ID 是对方给的，要拼进文件名
        if !id_ok(&file.msg_id) {
            return Err(Fail::Code("bad_format".into()));
        }
        let vault = self.vault(Path::new(&file.path)).map_err(write_failed)?;
        for _ in 0..2 {
            self.fetch_rest(from, file, vault.clone(), &progress).await?;
            let vault = vault.clone();
            let (part, path, want) = (part_of(file), PathBuf::from(&file.path), file.sha256.clone());
            let saved = blocking(move || {
                let go = AtomicBool::new(false);
                let got = match vault {
                    // 解不开的（密钥换过）也当作内容不对，重新取
                    Some(v) => v.read(&part).and_then(|r| hash_from(r, &go, |_| ())).unwrap_or_default(),
                    None => hash_file(&part, &go, |_| ())?,
                };
                if !got.eq_ignore_ascii_case(&want) {
                    std::fs::remove_file(&part).map_err(|e| format!("删除没收对的文件失败：{e}"))?;
                    return Ok(None);
                }
                let path = free_path(&path, &part);
                std::fs::rename(&part, &path).map_err(|e| format!("保存文件失败：{e}"))?;
                Ok(Some(path.to_string_lossy().into_owned()))
            });
            if let Some(path) = saved.await.map_err(write_failed)? {
                return Ok(path);
            }
        }
        Err(Fail::Code("hash_mismatch".into()))
    }

    /// 从 `.part` 的长度接着取，取到头为止。
    async fn fetch_rest(self: &Arc<Self>, from: &Target, file: &Fetch, vault: Option<Vault>, progress: &impl Fn(u64)) -> Result<(), Fail> {
        let (part, size) = (part_of(file), file.size);
        let (mut out, mut offset) = blocking(move || Part::open(&part, size, vault)).await.map_err(write_failed)?;
        progress(offset);
        while offset < size {
            let length = CHUNK.min(size - offset);
            let ask = json!({ "conv_id": file.conv_id, "msg_id": file.msg_id, "sha256": file.sha256, "offset": offset, "length": length });
            let d = self.request(from, "p2p.file", &ask).await?;
            let data = d["data"].as_str().and_then(|s| B64.decode(s).ok()).filter(|b| b.len() as u64 == length);
            let (Some(data), Some(true)) = (data, d["offset"].as_u64().map(|o| o == offset)) else {
                return Err(Fail::Net("对方给的内容不对".into()));
            };
            out = blocking(move || out.write(&data).map(|()| out)).await.map_err(write_failed)?;
            offset += length;
            progress(offset);
        }
        Ok(())
    }
}
