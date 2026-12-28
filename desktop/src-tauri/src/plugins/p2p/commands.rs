//! 直连插件给前端的命令和事件，两边的约定见 web/apps/client/src/desktop/p2p.ts。只有主窗口能调。

use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, OnceLock};

use serde::Serialize;
use serde_json::Value;
use tauri::ipc::{Channel, InvokeBody, Request};
use tauri::{AppHandle, Emitter, State, Webview};
use tokio::net::{TcpListener, UdpSocket};
use tokio::task::AbortHandle;

use super::conn::lock;
use super::discover::{broadcast_targets, lans, LanInfo, TCP_PORT, UDP_PORT};
use super::files::{discard_part, Fetch};
use super::identity::{DirectCert, InstallCert};
use super::node::{Event, Node, Target};
use super::vault::{Vault, INBOX_DIR};
use super::PeerRef;
use crate::plugins::store::{account_dir, main_only};

/// 服务端最多收 16 个地址（offline.md）。
const MAX_ADDRS: usize = 16;

/// 监听着的端口；广播的端口被占用时只是不能广播。
struct Bound {
    port: u16,
    udp: Option<Arc<UdpSocket>>,
}

#[derive(Default)]
pub struct P2p {
    node: OnceLock<Arc<Node>>,
    bound: tokio::sync::Mutex<Option<Bound>>,
    beacon: Mutex<Option<AbortHandle>>,
}

impl P2p {
    fn node(&self, app: &AppHandle) -> Arc<Node> {
        let make = || {
            let app = app.clone();
            Node::new(Box::new(move |event| {
                let name = if matches!(event, Event::Request { .. }) { "p2p://request" } else { "p2p://sighting" };
                if let Err(e) = app.emit_to("main", name, event) {
                    log::warn!("直连事件发不到界面：{e}");
                }
            }))
        };
        self.node.get_or_init(make).clone()
    }

    fn quiet(&self) {
        if let Some(task) = lock(&self.beacon).take() {
            task.abort();
        }
    }

    /// 退出登录、远程擦除：不再广播，断开全部连接。
    pub fn stop(&self, forget: bool) -> Result<(), String> {
        self.quiet();
        self.node.get().map_or(Ok(()), |n| n.close(forget))
    }
}

/// 开始监听并返回本机地址和端口；端口被占用、没有局域网地址时返回空，这台终端就不参与直连。
/// 可以重复调用：换了网络后要重新报地址。
#[tauri::command]
pub async fn p2p_bind(app: AppHandle, webview: Webview, state: State<'_, P2p>) -> Result<Option<LanInfo>, String> {
    main_only(&webview)?;
    let mut bound = state.bound.lock().await;
    if bound.is_none() {
        let tcp = match TcpListener::bind((Ipv4Addr::UNSPECIFIED, TCP_PORT)).await {
            Ok(tcp) => tcp,
            Err(e) => {
                log::warn!("直连端口 {TCP_PORT} 用不了：{e}");
                return Ok(None);
            }
        };
        let node = state.node(&app);
        tokio::spawn(node.clone().serve(tcp));
        let udp = match UdpSocket::bind((Ipv4Addr::UNSPECIFIED, UDP_PORT)).await.and_then(|s| s.set_broadcast(true).map(|()| s)) {
            Ok(s) => {
                let s = Arc::new(s);
                tokio::spawn(node.hear(s.clone()));
                Some(s)
            }
            Err(e) => {
                log::warn!("广播端口 {UDP_PORT} 用不了，只能按地址表直连：{e}");
                None
            }
        };
        *bound = Some(Bound { port: TCP_PORT, udp });
    }
    let lan_addrs: Vec<String> = lans().iter().take(MAX_ADDRS).map(|l| l.ip.to_string()).collect();
    Ok(bound.as_ref().filter(|_| !lan_addrs.is_empty()).map(|b| LanInfo { lan_addrs: lan_addrs.clone(), p2p_port: b.port }))
}

#[tauri::command]
pub async fn p2p_open(app: AppHandle, webview: Webview, state: State<'_, P2p>, me: PeerRef) -> Result<Option<DirectCert>, String> {
    main_only(&webview)?;
    let dir = account_dir(&app, me.user_id)?;
    Ok(state.node(&app).open(&dir, me))
}

#[tauri::command]
pub async fn p2p_close(webview: Webview, state: State<'_, P2p>, forget: bool) -> Result<(), String> {
    main_only(&webview)?;
    state.stop(forget)
}

#[tauri::command]
pub async fn p2p_csr(app: AppHandle, webview: Webview, state: State<'_, P2p>) -> Result<String, String> {
    main_only(&webview)?;
    state.node(&app).csr()
}

#[tauri::command]
pub async fn p2p_install(app: AppHandle, webview: Webview, state: State<'_, P2p>, cert: InstallCert) -> Result<DirectCert, String> {
    main_only(&webview)?;
    state.node(&app).install(&cert)
}

#[tauri::command]
pub async fn p2p_trust(app: AppHandle, webview: Webview, state: State<'_, P2p>, peers: Vec<PeerRef>, revoked: Vec<String>) -> Result<(), String> {
    main_only(&webview)?;
    state.node(&app).set_trust(peers, revoked);
    Ok(())
}

#[tauri::command]
pub async fn p2p_sign(app: AppHandle, webview: Webview, state: State<'_, P2p>, raw: String) -> Result<String, String> {
    main_only(&webview)?;
    state.node(&app).sign(&raw)
}

/// 对方明确拒绝时错误是“p2p:错误码”，其余是连不上、超时。
#[tauri::command]
pub async fn p2p_request(app: AppHandle, webview: Webview, state: State<'_, P2p>, to: Target, t: String, d: Value) -> Result<Value, String> {
    main_only(&webview)?;
    Ok(state.node(&app).request(&to, &t, &d).await?)
}

#[tauri::command]
pub async fn p2p_probe(app: AppHandle, webview: Webview, state: State<'_, P2p>, targets: Vec<Target>) -> Result<Vec<String>, String> {
    main_only(&webview)?;
    Ok(state.node(&app).probe(targets).await)
}

#[tauri::command]
pub async fn p2p_discover(app: AppHandle, webview: Webview, state: State<'_, P2p>, on: bool) -> Result<(), String> {
    main_only(&webview)?;
    state.quiet();
    if let (true, Some(Bound { port, udp: Some(udp) })) = (on, state.bound.lock().await.as_ref()) {
        let task = tokio::spawn(state.node(&app).beacon(udp.clone(), *port, broadcast_targets)).abort_handle();
        if let Some(old) = lock(&state.beacon).replace(task) {
            old.abort();
        }
    }
    Ok(())
}

#[tauri::command]
pub async fn p2p_fetch(
    app: AppHandle,
    webview: Webview,
    state: State<'_, P2p>,
    from: Target,
    file: Fetch,
    on_progress: Channel<u64>,
) -> Result<String, String> {
    main_only(&webview)?;
    let report = move |n| {
        let _ = on_progress.send(n);
    };
    Ok(state.node(&app).fetch(&from, &file, report).await?)
}

/// 删掉以后用不上的没收完的部分。
#[tauri::command]
pub async fn p2p_discard(webview: Webview, path: String, msg_id: String) -> Result<(), String> {
    main_only(&webview)?;
    discard_part(&path, &msg_id)
}

/// 交回对方请求的结果：code 是要回给对方的错误码，没有就是成功。
#[tauri::command]
pub async fn p2p_reply(app: AppHandle, webview: Webview, state: State<'_, P2p>, id: u64, d: Option<Value>, code: Option<String>) -> Result<(), String> {
    main_only(&webview)?;
    state.node(&app).reply(id, code.map_or(Ok(d.unwrap_or(Value::Null)), Err));
    Ok(())
}

fn inbox(app: &AppHandle, state: &P2p, name: &str) -> Result<PathBuf, String> {
    let me = state.node(app).me().ok_or("还没有登录")?;
    inbox_file(&account_dir(app, me.user_id)?, name)
}

/// 收件目录里的一个文件。扩展名来自对方给的文件名，所以只收普通的名字，不能指到别的目录去。
pub fn inbox_file(account: &Path, name: &str) -> Result<PathBuf, String> {
    let plain = |c: char| c.is_alphanumeric() || matches!(c, '-' | '_' | '.');
    if name.is_empty() || name.len() > 200 || name.starts_with('.') || name.ends_with('.') || !name.chars().all(plain) {
        return Err("文件名不对".into());
    }
    let dir = account.join(INBOX_DIR);
    std::fs::create_dir_all(&dir).map_err(|e| format!("创建目录失败：{e}"))?;
    Ok(dir.join(name))
}

#[tauri::command]
pub async fn p2p_inbox_path(app: AppHandle, webview: Webview, state: State<'_, P2p>, name: String) -> Result<String, String> {
    main_only(&webview)?;
    Ok(inbox(&app, &state, &name)?.to_string_lossy().into_owned())
}

/// 收件目录现在有多大、所在的磁盘还剩多少，都是字节。
#[derive(Debug, Serialize)]
pub struct InboxRoom {
    pub used: u64,
    pub free: u64,
}

/// 自动收图片之前看还放不放得下。
#[tauri::command]
pub async fn p2p_inbox_room(app: AppHandle, webview: Webview, state: State<'_, P2p>) -> Result<InboxRoom, String> {
    main_only(&webview)?;
    let me = state.node(&app).me().ok_or("还没有登录")?;
    inbox_room(&account_dir(&app, me.user_id)?)
}

pub fn inbox_room(account: &Path) -> Result<InboxRoom, String> {
    let dir = account.join(INBOX_DIR);
    std::fs::create_dir_all(&dir).map_err(|e| format!("创建目录失败：{e}"))?;
    let entries = std::fs::read_dir(&dir).map_err(|e| format!("读收件目录失败：{e}"))?;
    let used = entries.flatten().filter_map(|e| e.metadata().ok()).filter(|m| m.is_file()).map(|m| m.len()).sum();
    Ok(InboxRoom { used, free: free_space(&dir)? })
}

/// 本用户在这个目录所在的磁盘上还能写多少（有配额的按配额）。
#[cfg(windows)]
fn free_space(dir: &Path) -> Result<u64, String> {
    use windows::{core::HSTRING, Win32::Storage::FileSystem::GetDiskFreeSpaceExW};
    let mut free = 0;
    // SAFETY: 路径和写结果的位置在调用期间都有效
    unsafe { GetDiskFreeSpaceExW(&HSTRING::from(dir), Some(&mut free), None, None) }.map_err(|e| format!("查不到磁盘剩余空间：{e}"))?;
    Ok(free)
}

#[cfg(not(windows))]
fn free_space(_: &Path) -> Result<u64, String> {
    Err("只有 Windows 上能查磁盘剩余空间".into())
}

/// 删掉收件目录里的一个文件（服务端不给存档的消息自动收下的图片）；不在收件目录里的不动，返回 false。
#[tauri::command]
pub async fn p2p_inbox_remove(app: AppHandle, webview: Webview, state: State<'_, P2p>, path: String) -> Result<bool, String> {
    main_only(&webview)?;
    let me = state.node(&app).me().ok_or("还没有登录")?;
    remove_received(&account_dir(&app, me.user_id)?, Path::new(&path))
}

pub fn remove_received(account: &Path, path: &Path) -> Result<bool, String> {
    if path.parent() != Some(&account.join(INBOX_DIR)) || path.file_name().is_none() {
        return Ok(false);
    }
    match std::fs::remove_file(path) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(format!("删除收下的图片失败：{e}")),
        _ => Ok(true),
    }
}

/// 聊天文件的保留期到了（ws.md 的 retention）：删掉收件目录里 before（毫秒时间）之前的文件。用户另存到别处的不动。
#[tauri::command]
pub async fn p2p_inbox_prune(app: AppHandle, webview: Webview, state: State<'_, P2p>, before: u64) -> Result<usize, String> {
    main_only(&webview)?;
    let me = state.node(&app).me().ok_or("还没有登录")?;
    prune_inbox(&account_dir(&app, me.user_id)?, before)
}

/// 文件名开头是消息 ID（UUIDv7），里面有消息的时间：收到得晚的旧消息也按消息的时间算。
/// 对方把时间写得比收到的时间还晚的，按收到的时间算，免得一直删不掉。
pub fn prune_inbox(account: &Path, before: u64) -> Result<usize, String> {
    let entries = match std::fs::read_dir(account.join(INBOX_DIR)) {
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(0),
        r => r.map_err(|e| format!("读收件目录失败：{e}"))?,
    };
    let mut gone = 0;
    for entry in entries.flatten() {
        let Some(saved) = entry.metadata().ok().filter(|m| m.is_file()).and_then(|m| m.modified().ok()) else { continue };
        let saved = saved.duration_since(std::time::UNIX_EPOCH).map_or(0, |d| d.as_millis() as u64);
        let at = message_time(&entry.file_name().to_string_lossy()).map_or(saved, |t| t.min(saved));
        // 正被别的程序打开着就删不掉，下次登录服务端会再通知一次
        if at < before && std::fs::remove_file(entry.path()).is_ok() {
            gone += 1;
        }
    }
    Ok(gone)
}

/// 名字开头的 UUIDv7 里的毫秒时间。
fn message_time(name: &str) -> Option<u64> {
    let (id, dashes) = (name.get(..36)?, [8, 13, 18, 23]);
    let ok = id.char_indices().all(|(i, c)| if dashes.contains(&i) { c == '-' } else { c.is_ascii_hexdigit() });
    let time = format!("{}{}", &id[..8], &id[9..13]);
    (ok && id.as_bytes()[14] == b'7').then(|| u64::from_str_radix(&time, 16).ok()).flatten()
}

/// 把一段内容加密存进收件目录，返回路径。参数是原始字节：1 字节名字长度、名字、内容。
#[tauri::command]
pub async fn p2p_inbox_put(app: AppHandle, webview: Webview, state: State<'_, P2p>, request: Request<'_>) -> Result<String, String> {
    main_only(&webview)?;
    let InvokeBody::Raw(body) = request.body() else { return Err("要的是原始字节".into()) };
    let (name, data) = split_named(body).ok_or("内容不对")?;
    let path = inbox(&app, &state, name)?;
    let me = state.node(&app).me().ok_or("还没有登录")?;
    Vault::open(&account_dir(&app, me.user_id)?)?.put(&path, data)?;
    Ok(path.to_string_lossy().into_owned())
}

pub fn split_named(body: &[u8]) -> Option<(&str, &[u8])> {
    let (&len, rest) = body.split_first()?;
    let (name, data) = rest.split_at_checked(len.into())?;
    Some((std::str::from_utf8(name).ok()?, data))
}
