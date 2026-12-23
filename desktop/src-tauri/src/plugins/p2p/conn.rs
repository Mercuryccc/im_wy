//! 直连连接（docs/design/降级状态机.md §4.2、§4.3）：每个对端终端留一条，双方都能在上面发请求。
//! 帧是 4 字节大端长度 + JSON，最大 1 MB；请求有 `t`、`id`、`d`，响应带同一个 `id` 和 `ok`。

use std::collections::HashMap;
use std::io;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::{Duration, Instant};

use serde_json::{json, Value};
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::sync::{mpsc, oneshot, Semaphore};
use tokio::task::AbortHandle;
use tokio::time::{sleep, timeout};

use super::der::CertInfo;
use super::PeerRef;

const MAX_FRAME: usize = 1 << 20;
/// 空闲多久关闭。
const IDLE: Duration = Duration::from_secs(300);
/// 请求最多等多久；对方自己先在 ANSWER_TIMEOUT 内给出结果。
pub const REQUEST_TIMEOUT: Duration = Duration::from_secs(15);
pub const ANSWER_TIMEOUT: Duration = Duration::from_secs(12);
/// 被换下来的连接留多久，好把收到的请求答完。
const DRAIN: Duration = Duration::from_secs(20);
/// 两条连接相隔不到这么久，算两边同时连对方。
const SAME_TIME: Duration = Duration::from_secs(5);
/// 一条连接上同时处理的请求数，超过的回 busy。
const MAX_BUSY: usize = 16;

pub fn lock<T>(m: &Mutex<T>) -> MutexGuard<'_, T> {
    m.lock().unwrap_or_else(|e| e.into_inner())
}

/// 请求没有成功：对方明确拒绝，或连接断了、超时。
#[derive(Debug, Clone, PartialEq)]
pub enum Fail {
    Code(String),
    Closed,
    /// 发出去一直没有响应：对方可能已经断电、换了网络。
    Silent,
    Net(String),
}

impl From<Fail> for String {
    /// 前端按“p2p:错误码”区分对方的拒绝和网络问题（desktop/p2p.ts）。
    fn from(f: Fail) -> String {
        match f {
            Fail::Code(code) => format!("p2p:{code}"),
            Fail::Closed => "直连连接断开了".into(),
            Fail::Silent => "对方没有响应".into(),
            Fail::Net(e) => e,
        }
    }
}

pub type Reply = Result<Value, String>;

/// 对方发来的一个请求；`Err` 是要回给对方的错误码。
pub trait Handler: Send + Sync + 'static {
    fn handle(&self, from: Arc<CertInfo>, t: String, d: Value) -> impl std::future::Future<Output = Reply> + Send;
}

type Waiting = HashMap<u64, oneshot::Sender<Result<Value, Fail>>>;

pub struct Conn {
    pub info: Arc<CertInfo>,
    /// 发起这条连接的终端。
    initiator: String,
    since: Instant,
    tx: mpsc::Sender<Vec<u8>>,
    waiting: Mutex<Waiting>,
    next: AtomicU64,
    closed: AtomicBool,
    retired: AtomicBool,
    tasks: Mutex<Vec<AbortHandle>>,
}

impl Conn {
    pub fn start<S, H>(stream: S, info: CertInfo, initiator: String, handler: Arc<H>) -> Arc<Conn>
    where
        S: AsyncRead + AsyncWrite + Send + 'static,
        H: Handler,
    {
        let (tx, rx) = mpsc::channel(64);
        let conn = Arc::new(Conn {
            info: Arc::new(info),
            initiator,
            since: Instant::now(),
            tx,
            waiting: Mutex::default(),
            next: AtomicU64::new(1),
            closed: AtomicBool::new(false),
            retired: AtomicBool::new(false),
            tasks: Mutex::default(),
        });
        let (r, w) = tokio::io::split(stream);
        let mut tasks = lock(&conn.tasks);
        let c = conn.clone();
        tasks.push(tokio::spawn(async move { c.end(c.read_all(r, handler).await) }).abort_handle());
        let c = conn.clone();
        tasks.push(tokio::spawn(async move { c.end(write_all(w, rx).await) }).abort_handle());
        drop(tasks);
        conn
    }

    pub fn usable(&self) -> bool {
        !self.closed.load(Ordering::SeqCst) && !self.retired.load(Ordering::SeqCst)
    }

    pub fn closed(&self) -> bool {
        self.closed.load(Ordering::SeqCst)
    }

    /// 立即断开，没有结果的请求都按断开处理。
    pub fn close(&self) {
        if self.closed.swap(true, Ordering::SeqCst) {
            return;
        }
        for (_, tx) in lock(&self.waiting).drain() {
            let _ = tx.send(Err(Fail::Closed));
        }
        for task in lock(&self.tasks).drain(..) {
            task.abort();
        }
    }

    fn end(&self, r: io::Result<()>) {
        if let Err(e) = r {
            log::debug!("直连连接 {} 结束：{e}", self.info.peer.device_id);
        }
        self.close();
    }

    /// 不再用它发请求，过一会再关。
    fn retire(self: &Arc<Self>) {
        if !self.retired.swap(true, Ordering::SeqCst) {
            let c = self.clone();
            tokio::spawn(async move {
                sleep(DRAIN).await;
                c.close();
            });
        }
    }

    pub async fn request(&self, t: &str, d: &Value) -> Result<Value, Fail> {
        let id = self.next.fetch_add(1, Ordering::Relaxed);
        let frame = encode(&json!({ "t": t, "id": id, "d": d })).map_err(|e| Fail::Net(e.to_string()))?;
        let (tx, rx) = oneshot::channel();
        lock(&self.waiting).insert(id, tx);
        if self.closed() {
            self.close_one(id);
        }
        let done = timeout(REQUEST_TIMEOUT, async {
            self.tx.send(frame).await.map_err(|_| Fail::Closed)?;
            rx.await.unwrap_or(Err(Fail::Closed))
        })
        .await;
        lock(&self.waiting).remove(&id);
        done.unwrap_or_else(|_| {
            self.close(); // 对方没有反应：下一次重新连
            Err(Fail::Silent)
        })
    }

    /// 登记之后才发现连接已经关了：关闭时可能没看到这一个。
    fn close_one(&self, id: u64) {
        if let Some(tx) = lock(&self.waiting).remove(&id) {
            let _ = tx.send(Err(Fail::Closed));
        }
    }

    async fn read_all<R: AsyncRead + Unpin, H: Handler>(self: &Arc<Self>, mut r: R, handler: Arc<H>) -> io::Result<()> {
        let slots = Arc::new(Semaphore::new(MAX_BUSY));
        loop {
            let frame = timeout(IDLE, read_frame(&mut r)).await.map_err(|_| io::Error::new(io::ErrorKind::TimedOut, "空闲"))??;
            let id = frame["id"].as_u64().ok_or_else(|| bad("帧里没有 id"))?;
            if let Some(ok) = frame["ok"].as_bool() {
                if let Some(tx) = lock(&self.waiting).remove(&id) {
                    let code = || frame["err"]["code"].as_str().unwrap_or("internal").to_string();
                    let _ = tx.send(if ok { Ok(frame["d"].clone()) } else { Err(Fail::Code(code())) });
                }
                continue;
            }
            let t = frame["t"].as_str().ok_or_else(|| bad("帧里没有 t"))?.to_string();
            let reply = match t.as_str() {
                "p2p.msg" => "p2p.ack",
                "p2p.file" => "p2p.chunk",
                _ => "res",
            };
            let Ok(slot) = slots.clone().try_acquire_owned() else {
                // 不等：等着写响应时停止读，两边会互相卡住
                let _ = self.tx.try_send(encode(&answer(reply, id, Err("busy".into())))?);
                continue;
            };
            let (c, h, d) = (self.clone(), handler.clone(), frame["d"].clone());
            tokio::spawn(async move {
                let r = if reply == "res" { Err("unknown_type".into()) } else { h.handle(c.info.clone(), t, d).await };
                if let Ok(frame) = encode(&answer(reply, id, r)) {
                    let _ = c.tx.send(frame).await;
                }
                drop(slot);
            });
        }
    }
}

fn answer(t: &str, id: u64, r: Reply) -> Value {
    match r {
        Ok(d) => json!({ "t": t, "id": id, "ok": true, "d": d }),
        Err(code) => json!({ "t": t, "id": id, "ok": false, "err": { "code": code, "msg": message(&code) } }),
    }
}

fn message(code: &str) -> &'static str {
    match code {
        "bad_format" => "格式不对",
        "bad_signature" => "签名不对",
        "revoked" => "证书已吊销",
        "conv_unknown" => "没有这个会话",
        "not_contact" => "不是联系人",
        "not_member" => "不在这个群里",
        "not_allowed" => "不允许的内容",
        "busy" => "暂时处理不了",
        "file_gone" => "文件已被移动或改动",
        "not_found" => "没有这个文件",
        "unknown_type" => "不认识的请求",
        _ => "处理出错",
    }
}

fn bad(why: &str) -> io::Error {
    io::Error::new(io::ErrorKind::InvalidData, why)
}

pub fn encode(v: &Value) -> io::Result<Vec<u8>> {
    let mut out = vec![0; 4];
    serde_json::to_writer(&mut out, v)?;
    let len = out.len() - 4;
    if len > MAX_FRAME {
        return Err(bad("帧太大"));
    }
    out[..4].copy_from_slice(&(len as u32).to_be_bytes());
    Ok(out)
}

pub async fn read_frame<R: AsyncRead + Unpin>(r: &mut R) -> io::Result<Value> {
    let len = r.read_u32().await? as usize;
    if len > MAX_FRAME {
        return Err(bad("帧太大"));
    }
    let mut buf = vec![0; len];
    r.read_exact(&mut buf).await?;
    serde_json::from_slice(&buf).map_err(|_| bad("不是 JSON"))
}

async fn write_all<W: AsyncWrite + Unpin>(mut w: W, mut rx: mpsc::Receiver<Vec<u8>>) -> io::Result<()> {
    while let Some(frame) = rx.recv().await {
        let sent = timeout(REQUEST_TIMEOUT, async {
            w.write_all(&frame).await?;
            w.flush().await
        });
        sent.await.map_err(|_| io::Error::new(io::ErrorKind::TimedOut, "写不出去"))??;
    }
    Ok(())
}

/// 建好的连接。
#[derive(Default)]
pub struct Pool(Mutex<Vec<Arc<Conn>>>);

impl Pool {
    pub fn get(&self, peer: &PeerRef) -> Option<Arc<Conn>> {
        lock(&self.0).iter().find(|c| c.usable() && c.info.peer == *peer).cloned()
    }

    /// 加入一条新连接。和同一台终端已有的那条只留一条：两边同时连对方时留 device_id 较小的一方发起的，
    /// 其余时候留新的（对方会重新连，说明旧的多半已经断了，只是本机还不知道）；另一条不再用来发请求，答完已经收到的再关。
    pub fn add(&self, conn: Arc<Conn>) {
        let mut list = lock(&self.0);
        list.retain(|c| !c.closed());
        if let Some(old) = list.iter().find(|c| c.usable() && c.info.peer == conn.info.peer) {
            let both = conn.since.duration_since(old.since) < SAME_TIME;
            if both && old.initiator < conn.initiator { conn.retire() } else { old.retire() }
        }
        list.push(conn);
    }

    /// 换了证书：原来的连接都不再用来发请求，对方认的还是旧证书。
    pub fn retire_all(&self) {
        lock(&self.0).iter().for_each(|c| c.retire());
    }

    /// 关掉不再可信的。
    pub fn check(&self, allowed: impl Fn(&CertInfo) -> bool) {
        lock(&self.0).retain(|c| {
            if !allowed(&c.info) {
                c.close();
            }
            !c.closed()
        });
    }

    pub fn len(&self) -> usize {
        lock(&self.0).iter().filter(|c| !c.closed()).count()
    }

    pub fn is_empty(&self) -> bool {
        self.len() == 0
    }
}
