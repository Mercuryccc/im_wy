//! 本机的直连端点：监听、按需建连接、收发请求。不依赖 Tauri，测试里可以在一个或两个进程里起多个。

use std::collections::HashMap;
use std::net::SocketAddr;
use std::path::Path;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use base64::{engine::general_purpose::STANDARD as B64, Engine};
use ring::signature::{UnparsedPublicKey, ECDSA_P256_SHA256_ASN1};
use rustls::pki_types::{CertificateDer, ServerName};
use rustls::ServerConfig;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{oneshot, Semaphore};
use tokio::time::timeout;
use tokio_rustls::{TlsAcceptor, TlsConnector};

use super::conn::{lock, Conn, Fail, Handler, Pool, Reply, ANSWER_TIMEOUT};
use super::der::{cert_info, CertInfo};
use super::identity::{DirectCert, Identity, InstallCert};
use super::tls::{client_config, server_config, Trust};
use super::PeerRef;

/// 建连（含 TLS）最多多久。
const CONNECT_TIMEOUT: Duration = Duration::from_secs(5);
/// 同时在握手的连接数：没通过认证的不能把资源占满。
const MAX_HANDSHAKES: usize = 64;

/// 一台要连的终端，字段同 link.ts 的 DirectTarget。
#[derive(Debug, Clone, Deserialize)]
pub struct Target {
    #[serde(flatten)]
    pub peer: PeerRef,
    pub addrs: Vec<String>,
}

/// 连接对方的证书里的身份，字段同 link.ts 的 DirectIdentity。
#[derive(Debug, Clone, Serialize)]
pub struct From {
    #[serde(flatten)]
    pub peer: PeerRef,
    pub serial: String,
}

/// 交给前端的事。
#[derive(Debug, Clone, Serialize)]
#[serde(untagged)]
pub enum Event {
    /// 对方的请求，用 `reply` 交回结果。
    Request {
        id: u64,
        from: From,
        t: String,
        d: Value,
        #[serde(skip_serializing_if = "Option::is_none")]
        verified: Option<bool>,
    },
    /// 广播里看到的一台终端。
    Sighting {
        #[serde(flatten)]
        peer: PeerRef,
        addr: String,
    },
}

pub type Emit = Box<dyn Fn(Event) + Send + Sync>;

pub struct Node {
    pub trust: Arc<Trust>,
    identity: Mutex<Option<Identity>>,
    server: Mutex<Option<Arc<ServerConfig>>>,
    pub pool: Pool,
    /// 每个对端同时只建一条连接。
    dialing: Mutex<HashMap<PeerRef, Arc<tokio::sync::Mutex<()>>>>,
    asked: Mutex<HashMap<u64, oneshot::Sender<Reply>>>,
    next: AtomicU64,
    pub(super) emit: Emit,
}

impl Node {
    pub fn new(emit: Emit) -> Arc<Node> {
        Arc::new(Node {
            trust: Arc::default(),
            identity: Mutex::default(),
            server: Mutex::default(),
            pool: Pool::default(),
            dialing: Mutex::default(),
            asked: Mutex::default(),
            next: AtomicU64::new(1),
            emit,
        })
    }

    // ---------- 身份 ----------

    /// 登录后载入这个账号的密钥和证书；之后才接受别人的连接。
    pub fn open(&self, dir: &Path, me: PeerRef) -> Option<DirectCert> {
        self.pool.check(|_| false);
        self.set_identity(Some(Identity::open(dir, me)))
    }

    pub fn set_identity(&self, id: Option<Identity>) -> Option<DirectCert> {
        let server = id.as_ref().filter(|i| i.cert.is_some()).and_then(|i| {
            server_config(i, &self.trust).inspect_err(|e| log::warn!("直连不能接受连接：{e}")).ok()
        });
        let cert = id.as_ref().and_then(|i| i.cert.as_ref()).map(|c| c.summary());
        *lock(&self.server) = server;
        *lock(&self.identity) = id;
        cert
    }

    pub fn me(&self) -> Option<PeerRef> {
        lock(&self.identity).as_ref().map(|i| i.me.clone())
    }

    pub fn csr(&self) -> Result<String, String> {
        lock(&self.identity).as_mut().ok_or("还没有登录")?.csr()
    }

    pub fn install(&self, cert: &InstallCert) -> Result<DirectCert, String> {
        let mut id = lock(&self.identity);
        let id = id.as_mut().ok_or("还没有登录")?;
        let done = id.install(cert)?;
        *lock(&self.server) = Some(server_config(id, &self.trust)?);
        Ok(done)
    }

    /// 用设备私钥给消息签名；都是 Base64。
    pub fn sign(&self, raw: &str) -> Result<String, String> {
        let data = B64.decode(raw).map_err(|_| "要签名的内容不是 Base64")?;
        let id = lock(&self.identity);
        let sig = id.as_ref().and_then(|i| i.keys()).ok_or("本机没有设备密钥")?.sign(&data)?;
        Ok(B64.encode(sig))
    }

    /// 换名单和吊销列表；已经建好的连接按新的再查一遍。
    pub fn set_trust(&self, peers: Vec<PeerRef>, revoked: Vec<String>) {
        self.trust.set(peers, revoked);
        self.pool.check(|info| self.trust.check(info).is_ok());
    }

    /// 退出登录：断开全部连接；forget 时删掉证书。
    pub fn close(&self, forget: bool) -> Result<(), String> {
        *lock(&self.server) = None;
        let id = lock(&self.identity).take();
        self.pool.check(|_| false);
        lock(&self.asked).clear();
        match id {
            Some(mut id) if forget => id.forget(),
            _ => Ok(()),
        }
    }

    // ---------- 连接 ----------

    pub async fn serve(self: Arc<Self>, listener: TcpListener) {
        let slots = Arc::new(Semaphore::new(MAX_HANDSHAKES));
        loop {
            let Ok(slot) = slots.clone().acquire_owned().await else { return };
            let stream = match listener.accept().await {
                Ok((stream, _)) => stream,
                Err(e) => {
                    log::debug!("接受直连连接出错：{e}");
                    tokio::time::sleep(Duration::from_millis(200)).await;
                    continue;
                }
            };
            let Some(config) = lock(&self.server).clone() else { continue }; // 没登录或没有证书
            let node = self.clone();
            tokio::spawn(async move {
                // 探测只连一下就关，也走到这里；不算错
                if let Ok(Ok(tls)) = timeout(CONNECT_TIMEOUT, TlsAcceptor::from(config).accept(stream)).await {
                    if let Some(info) = peer_info(tls.get_ref().1.peer_certificates()) {
                        let initiator = info.peer.device_id.clone();
                        node.keep(tls, info, initiator);
                    }
                }
                drop(slot);
            });
        }
    }

    fn keep<S>(self: &Arc<Self>, stream: S, info: CertInfo, initiator: String) -> Arc<Conn>
    where
        S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Send + 'static,
    {
        let conn = Conn::start(stream, info, initiator, self.clone());
        self.pool.add(conn.clone());
        // 握手期间可能换了名单，或者退出了登录
        if self.me().is_none() || self.trust.check(&conn.info).is_err() {
            conn.close();
        }
        conn
    }

    /// 找一条能用的连接，没有就建。第二项表示是不是原来就有的。
    async fn connect(self: &Arc<Self>, to: &Target) -> Result<(Arc<Conn>, bool), Fail> {
        if let Some(c) = self.pool.get(&to.peer) {
            return Ok((c, true));
        }
        let gate = lock(&self.dialing).entry(to.peer.clone()).or_default().clone();
        let _one = gate.lock().await;
        if let Some(c) = self.pool.get(&to.peer) {
            return Ok((c, true));
        }
        let (config, me) = {
            let id = lock(&self.identity);
            let id = id.as_ref().ok_or_else(|| Fail::Net("还没有登录".into()))?;
            (client_config(id, &self.trust, to.peer.clone()).map_err(Fail::Net)?, id.me.device_id.clone())
        };
        let mut last = "没有对方的地址".to_string();
        for addr in &to.addrs {
            let Ok(addr) = addr.parse::<SocketAddr>() else { continue };
            let dial = async {
                let tcp = TcpStream::connect(addr).await?;
                let _ = tcp.set_nodelay(true);
                TlsConnector::from(config.clone()).connect(ServerName::IpAddress(addr.ip().into()), tcp).await
            };
            match timeout(CONNECT_TIMEOUT, dial).await {
                Ok(Ok(tls)) => {
                    let info = peer_info(tls.get_ref().1.peer_certificates()).ok_or_else(|| Fail::Net("对方没有证书".into()))?;
                    let conn = self.keep(tls, info, me);
                    // 对方也刚好连过来时，用留下的那条
                    return Ok((self.pool.get(&to.peer).unwrap_or(conn), false));
                }
                Ok(Err(e)) => last = format!("连不上 {addr}：{e}"),
                Err(_) => last = format!("连不上 {addr}：超时"),
            }
        }
        Err(Fail::Net(last))
    }

    /// 发一个请求并等结果。原来的连接断了就重新连一次再发：请求重复到达没有影响。
    pub async fn request(self: &Arc<Self>, to: &Target, t: &str, d: &Value) -> Result<Value, Fail> {
        let (conn, reused) = self.connect(to).await?;
        match conn.request(t, d).await {
            Err(Fail::Closed) if reused => self.connect(to).await?.0.request(t, d).await,
            r => r,
        }
    }

    // ---------- 前端处理对方的请求 ----------

    /// 交给前端处理，等它用 `reply` 交回结果。前端没有及时交回时按暂时处理不了回给对方。
    pub(super) async fn ask(&self, from: &CertInfo, t: String, d: Value, verified: Option<bool>) -> Reply {
        let id = self.next.fetch_add(1, Ordering::Relaxed);
        let (tx, rx) = oneshot::channel();
        lock(&self.asked).insert(id, tx);
        let from = From { peer: from.peer.clone(), serial: from.serial.clone() };
        (self.emit)(Event::Request { id, from, t, d, verified });
        let r = timeout(ANSWER_TIMEOUT, rx).await;
        lock(&self.asked).remove(&id);
        match r {
            Ok(Ok(r)) => r,
            _ => Err("busy".into()),
        }
    }

    pub fn reply(&self, id: u64, r: Reply) {
        if let Some(tx) = lock(&self.asked).remove(&id) {
            let _ = tx.send(r);
        }
    }
}

fn peer_info(certs: Option<&[CertificateDer<'_>]>) -> Option<CertInfo> {
    cert_info(certs?.first()?)
}

impl Handler for Node {
    async fn handle(&self, from: Arc<CertInfo>, t: String, d: Value) -> Reply {
        if t == "p2p.file" {
            return self.send_chunk(&from, d).await;
        }
        let verified = verify(&from.public_key, &d);
        self.ask(&from, t, d, Some(verified)).await
    }
}

/// 用对方证书的公钥验 raw 的签名。
fn verify(public_key: &[u8], d: &Value) -> bool {
    let part = |k: &str| d[k].as_str().and_then(|s| B64.decode(s).ok());
    match (part("raw"), part("sig")) {
        (Some(raw), Some(sig)) => UnparsedPublicKey::new(&ECDSA_P256_SHA256_ASN1, public_key).verify(&raw, &sig).is_ok(),
        _ => false,
    }
}
