//! 一个直连端点加上代替界面的应答：收到的消息记下来并确认，文件按登记的给。
#![allow(dead_code)]

use std::collections::HashMap;
use std::net::SocketAddr;
use std::path::Path;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, OnceLock, Weak};
use std::time::Duration;

use im_desktop::plugins::p2p::files::Fetch;
use im_desktop::plugins::p2p::identity::Identity;
use im_desktop::plugins::p2p::node::{Event, Node, Target};
use im_desktop::plugins::p2p::PeerRef;
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};

/// 收到的一条消息：谁发的、内容、签名对不对。
pub type Got = (PeerRef, Value, Option<bool>);

pub struct Peer {
    pub node: Arc<Node>,
    pub me: PeerRef,
    pub addr: SocketAddr,
    pub got: Arc<Mutex<Vec<Got>>>,
    /// 每条消息来的那条连接上，对方证书的序列号。
    pub serials: Arc<Mutex<Vec<String>>>,
    pub seen: Arc<Mutex<Vec<(PeerRef, String)>>>,
    pub files: Arc<Mutex<HashMap<String, Value>>>,
}

impl Peer {
    pub async fn start(id: Identity) -> Peer {
        let me = id.me.clone();
        let (got, seen, files) = (Arc::new(Mutex::new(Vec::new())), Arc::new(Mutex::new(Vec::new())), Arc::new(Mutex::new(HashMap::new())));
        let serials: Arc<Mutex<Vec<String>>> = Arc::default();
        let sn = serials.clone();
        let slot: Arc<OnceLock<Weak<Node>>> = Arc::default();
        let (g, s, f, n) = (got.clone(), seen.clone(), files.clone(), slot.clone());
        let node = Node::new(Box::new(move |e| match e {
            Event::Sighting { peer, addr } => s.lock().unwrap().push((peer, addr)),
            Event::Request { id, from, t, d, verified } => {
                let reply = if t == "p2p.file" {
                    f.lock().unwrap().get(d["msg_id"].as_str().unwrap_or("")).cloned().ok_or("not_found".to_string())
                } else if d["raw"] == "c2xvdw==" {
                    return; // “slow”：一直不回
                } else {
                    g.lock().unwrap().push((from.peer, d, verified));
                    sn.lock().unwrap().push(from.serial);
                    if verified == Some(true) { Ok(json!({ "id": "ok" })) } else { Err("bad_signature".into()) }
                };
                if let Some(node) = n.get().and_then(Weak::upgrade) {
                    node.reply(id, reply);
                }
            }
        }));
        slot.set(Arc::downgrade(&node)).unwrap();
        node.set_identity(Some(id));
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        tokio::spawn(node.clone().serve(listener));
        Peer { node, me, addr, got, serials, seen, files }
    }

    pub fn target(&self) -> Target {
        target(&self.me, self.addr)
    }

    /// 签好名的一条消息。
    pub fn message(&self, text: &str) -> Value {
        use base64::{engine::general_purpose::STANDARD, Engine};
        let raw = STANDARD.encode(text);
        json!({ "sig": self.node.sign(&raw).unwrap(), "raw": raw })
    }

    pub async fn send(&self, to: &Target, text: &str) -> Result<Value, String> {
        self.node.request(to, "p2p.msg", &self.message(text)).await.map_err(Into::into)
    }

    /// 登记一个可以给出去的文件，返回对方取它要用的参数。
    pub fn share(&self, msg_id: &str, path: &Path, save: &Path) -> Fetch {
        let data = std::fs::read(path).unwrap();
        let sha256: String = Sha256::digest(&data).iter().map(|b| format!("{b:02x}")).collect();
        self.files.lock().unwrap().insert(msg_id.into(), json!({ "path": path, "size": data.len(), "sha256": sha256 }));
        Fetch { conv_id: 1, msg_id: msg_id.into(), size: data.len() as u64, sha256, path: save.to_str().unwrap().into() }
    }
}

/// 夹在中间的转发：冻住以后两边都收不到东西，连接却不断，像对方断了电。
pub struct Gate {
    pub addr: SocketAddr,
    frozen: Arc<AtomicBool>,
}

impl Gate {
    pub async fn start(to: SocketAddr) -> Gate {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let (addr, frozen) = (listener.local_addr().unwrap(), Arc::new(AtomicBool::new(false)));
        let stop = frozen.clone();
        tokio::spawn(async move {
            while let Ok((near, _)) = listener.accept().await {
                let (nr, nw) = near.into_split();
                let (fr, fw) = TcpStream::connect(to).await.unwrap().into_split();
                for (mut r, mut w) in [(nr, fw), (fr, nw)] {
                    let stop = stop.clone();
                    tokio::spawn(async move {
                        let mut buf = vec![0; 1 << 16];
                        loop {
                            let n = r.read(&mut buf).await.unwrap_or(0);
                            if stop.load(Ordering::SeqCst) {
                                std::future::pending::<()>().await; // 一边断开了，另一边也不知道
                            }
                            if n == 0 || w.write_all(&buf[..n]).await.is_err() {
                                break;
                            }
                        }
                    });
                }
            }
        });
        Gate { addr, frozen }
    }

    pub fn freeze(&self) {
        self.frozen.store(true, Ordering::SeqCst);
    }
}

pub fn target(peer: &PeerRef, addr: SocketAddr) -> Target {
    Target { peer: peer.clone(), addrs: vec![addr.to_string()] }
}

pub fn run<T>(f: impl std::future::Future<Output = T>) -> T {
    tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap().block_on(f)
}

/// 等条件成立，最多 5 秒。
pub async fn until(what: &str, ok: impl Fn() -> bool) {
    for _ in 0..250 {
        if ok() {
            return;
        }
        tokio::time::sleep(Duration::from_millis(20)).await;
    }
    panic!("等不到：{what}");
}

/// 有规律但每块都不同的内容。
pub fn bytes(len: usize) -> Vec<u8> {
    (0..len).map(|i| (i * 31 + i / 4096) as u8).collect()
}
