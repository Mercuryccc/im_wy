//! 直连插件给前端的命令和事件，两边的约定见 web/apps/client/src/desktop/p2p.ts。只有主窗口能调。

use std::net::Ipv4Addr;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, OnceLock};

use serde_json::Value;
use tauri::ipc::{Channel, InvokeBody, Request};
use tauri::{AppHandle, Emitter, State, Webview};
use tokio::net::{TcpListener, UdpSocket};
use tokio::task::AbortHandle;

use super::conn::lock;
use super::discover::{broadcast_targets, lans, LanInfo, TCP_PORT, UDP_PORT};
use super::files::Fetch;
use super::identity::{DirectCert, InstallCert};
use super::node::{Event, Node, Target};
use super::PeerRef;
use crate::plugins::store::{account_dir, main_only, write_atomic};

/// 收到的图片、没有本机路径的截图放在账号目录的这个子目录里，远程擦除时一起删掉。
const INBOX_DIR: &str = "direct";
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
) -> Result<(), String> {
    main_only(&webview)?;
    let report = move |n| {
        let _ = on_progress.send(n);
    };
    Ok(state.node(&app).fetch(&from, &file, report).await?)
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

/// 聊天文件的保留期到了（ws.md 的 retention）：删掉收件目录里早于 before（毫秒时间）的文件。用户另存到别处的不动。
#[tauri::command]
pub async fn p2p_inbox_prune(app: AppHandle, webview: Webview, state: State<'_, P2p>, before: u64) -> Result<usize, String> {
    main_only(&webview)?;
    let me = state.node(&app).me().ok_or("还没有登录")?;
    prune_inbox(&account_dir(&app, me.user_id)?, before)
}

pub fn prune_inbox(account: &Path, before: u64) -> Result<usize, String> {
    let entries = match std::fs::read_dir(account.join(INBOX_DIR)) {
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(0),
        r => r.map_err(|e| format!("读收件目录失败：{e}"))?,
    };
    let cutoff = std::time::UNIX_EPOCH + std::time::Duration::from_millis(before);
    let mut gone = 0;
    for entry in entries.flatten() {
        let old = entry.metadata().is_ok_and(|m| m.is_file() && m.modified().is_ok_and(|t| t < cutoff));
        // 正被别的程序打开着就删不掉，下次登录服务端会再通知一次
        if old && std::fs::remove_file(entry.path()).is_ok() {
            gone += 1;
        }
    }
    Ok(gone)
}

/// 把一段内容存进收件目录，返回路径。参数是原始字节：1 字节名字长度、名字、内容。
#[tauri::command]
pub async fn p2p_inbox_put(app: AppHandle, webview: Webview, state: State<'_, P2p>, request: Request<'_>) -> Result<String, String> {
    main_only(&webview)?;
    let InvokeBody::Raw(body) = request.body() else { return Err("要的是原始字节".into()) };
    let (name, data) = split_named(body).ok_or("内容不对")?;
    let path = inbox(&app, &state, name)?;
    write_atomic(&path, data)?;
    Ok(path.to_string_lossy().into_owned())
}

pub fn split_named(body: &[u8]) -> Option<(&str, &[u8])> {
    let (&len, rest) = body.split_first()?;
    let (name, data) = rest.split_at_checked(len.into())?;
    Some((std::str::from_utf8(name).ok()?, data))
}
