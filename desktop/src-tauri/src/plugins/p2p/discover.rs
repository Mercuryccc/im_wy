//! 发现（docs/design/降级状态机.md §3）：本网段 UDP 广播，跨网段按地址表试连。
//! 广播谁都能伪造，只当候选地址：身份以 TLS 握手时的证书为准。

use std::net::{Ipv4Addr, SocketAddr, SocketAddrV4};
use std::sync::Arc;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tokio::net::{TcpStream, UdpSocket};
use tokio::sync::Semaphore;
use tokio::task::JoinSet;
use tokio::time::{sleep, timeout};

use super::node::{Event, Node, Target};
use super::PeerRef;

pub const TCP_PORT: u16 = 47100;
pub const UDP_PORT: u16 = 47101;
const MAX_HELLO: usize = 512;
const PROBE_TIMEOUT: Duration = Duration::from_secs(3);
const MAX_PROBES: usize = 32;

/// 本机的一个局域网 IPv4 地址和子网前缀长度。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Lan {
    pub ip: Ipv4Addr,
    pub prefix: u8,
}

impl Lan {
    pub fn broadcast(&self) -> Ipv4Addr {
        let host = u32::MAX.checked_shr(self.prefix.into()).unwrap_or(0);
        Ipv4Addr::from(u32::from(self.ip) | host)
    }
}

/// 能给别人连的地址：不含回环、169.254 开头的（没分到地址）和组播。
pub fn usable(ip: Ipv4Addr) -> bool {
    !(ip.is_loopback() || ip.is_link_local() || ip.is_multicast() || ip.is_unspecified() || ip.is_broadcast())
}

/// 第 n 次广播之后隔多久再发：第 1 分钟每 10 秒，之后每 60 秒。
pub fn beacon_gap(n: u32) -> Duration {
    Duration::from_secs(if n < 6 { 10 } else { 60 })
}

pub fn hello(me: &PeerRef, port: u16) -> Vec<u8> {
    json!({ "t": "p2p.hello", "d": { "v": 1, "user_id": me.user_id, "device_id": me.device_id, "port": port } }).to_string().into_bytes()
}

/// 读一个广播，返回是谁、直连端口。
pub fn parse_hello(data: &[u8]) -> Option<(PeerRef, u16)> {
    if data.len() > MAX_HELLO {
        return None;
    }
    let v: Value = serde_json::from_slice(data).ok()?;
    let d = &v["d"];
    if v["t"] != "p2p.hello" || d["v"] != 1 {
        return None;
    }
    let peer = PeerRef { user_id: d["user_id"].as_i64()?, device_id: d["device_id"].as_str()?.to_string() };
    let port = d["port"].as_u64().and_then(|p| u16::try_from(p).ok()).filter(|p| *p > 0)?;
    Some((peer, port))
}

/// 要试连的地址。不含本机自己的：几台电脑都有同样地址的虚拟网卡时，连上的是自己。
pub fn worth_trying(addrs: &[String], own: &[Lan]) -> Vec<SocketAddr> {
    let parsed = addrs.iter().filter_map(|a| a.parse::<SocketAddr>().ok());
    parsed.filter(|a| own.iter().all(|l| a.ip() != l.ip)).collect()
}

/// 同时试一台终端的全部地址，有一个连得上就行：排在前面的虚拟网卡地址可能要等很久才报错。
async fn any_open(addrs: Vec<SocketAddr>) -> bool {
    let mut tries = JoinSet::new();
    for addr in addrs {
        tries.spawn(async move { matches!(timeout(PROBE_TIMEOUT, TcpStream::connect(addr)).await, Ok(Ok(_))) });
    }
    while let Some(r) = tries.join_next().await {
        if r.unwrap_or(false) {
            return true;
        }
    }
    false
}

impl Node {
    /// 一直收广播；没登录、是自己发的、不在地址表里的都丢掉。
    pub async fn hear(self: Arc<Self>, socket: Arc<UdpSocket>) {
        let mut buf = [0; MAX_HELLO + 1];
        loop {
            let (n, from) = match socket.recv_from(&mut buf).await {
                Ok(r) => r,
                Err(_) => {
                    sleep(Duration::from_millis(200)).await; // Windows 上前一次发送被拒绝也会在这里报错
                    continue;
                }
            };
            let Some((peer, port)) = parse_hello(&buf[..n]) else { continue };
            if self.me().is_none_or(|me| me == peer) || !self.trust.knows(&peer) {
                continue;
            }
            // 地址用数据报的来源，不信报文里写的
            (self.emit)(Event::Sighting { peer, addr: SocketAddr::new(from.ip(), port).to_string() });
        }
    }

    /// 一直发广播，直到任务被取消。每次重新取一遍地址：中途可能换了网络。
    pub async fn beacon(self: Arc<Self>, socket: Arc<UdpSocket>, port: u16, targets: impl Fn() -> Vec<SocketAddr>) {
        let mut n = 1;
        loop {
            if let Some(me) = self.me() {
                let data = hello(&me, port);
                for to in targets() {
                    if let Err(e) = socket.send_to(&data, to).await {
                        log::debug!("广播发不到 {to}：{e}");
                    }
                }
            }
            sleep(beacon_gap(n)).await;
            n = n.saturating_add(1);
        }
    }

    /// 逐个试连，返回连得上的 device_id。只看端口通不通，马上关掉，不做 TLS。
    pub async fn probe(&self, targets: Vec<Target>) -> Vec<String> {
        let (slots, own) = (Arc::new(Semaphore::new(MAX_PROBES)), lans());
        let mut jobs = Vec::new();
        let mut up = Vec::new();
        for t in targets {
            if self.pool.get(&t.peer).is_some() {
                up.push(t.peer.device_id);
                continue;
            }
            let (slots, addrs) = (slots.clone(), worth_trying(&t.addrs, &own));
            jobs.push(tokio::spawn(async move {
                let _slot = slots.acquire_owned().await.ok()?;
                any_open(addrs).await.then_some(t.peer.device_id)
            }));
        }
        for job in jobs {
            up.extend(job.await.ok().flatten());
        }
        up
    }
}

/// 字段同 client.ts 的 LanInfo。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct LanInfo {
    pub lan_addrs: Vec<String>,
    pub p2p_port: u16,
}

/// 各网段的广播地址。用 255.255.255.255 时 Windows 只从一块网卡发出去，所以逐个网段发。
pub fn broadcast_targets() -> Vec<SocketAddr> {
    lans().iter().map(|l| SocketAddrV4::new(l.broadcast(), UDP_PORT).into()).collect()
}

/// 本机正在用的网卡的全部局域网 IPv4。
#[cfg(windows)]
pub fn lans() -> Vec<Lan> {
    use windows::Win32::Foundation::{ERROR_BUFFER_OVERFLOW, ERROR_SUCCESS};
    use windows::Win32::NetworkManagement::IpHelper::{
        GetAdaptersAddresses, GAA_FLAG_SKIP_ANYCAST, GAA_FLAG_SKIP_DNS_SERVER, GAA_FLAG_SKIP_MULTICAST, IP_ADAPTER_ADDRESSES_LH,
    };
    use windows::Win32::NetworkManagement::Ndis::IfOperStatusUp;
    use windows::Win32::Networking::WinSock::{AF_INET, SOCKADDR_IN};

    let flags = GAA_FLAG_SKIP_ANYCAST | GAA_FLAG_SKIP_MULTICAST | GAA_FLAG_SKIP_DNS_SERVER;
    let mut size = 16 * 1024u32;
    for _ in 0..3 {
        // 按 8 字节对齐：里面是带指针的结构
        let mut buf = vec![0u64; size.div_ceil(8) as usize];
        let first = buf.as_mut_ptr().cast::<IP_ADAPTER_ADDRESSES_LH>();
        let code = unsafe { GetAdaptersAddresses(AF_INET.0.into(), flags, None, Some(first), &mut size) };
        if code == ERROR_BUFFER_OVERFLOW.0 {
            continue;
        }
        if code != ERROR_SUCCESS.0 {
            return Vec::new(); // 没有网卡
        }
        let mut out: Vec<Lan> = Vec::new();
        let mut adapter = first.cast_const();
        // 链表里的指针都指向 buf 里面，buf 在循环结束前一直有效
        while let Some(a) = unsafe { adapter.as_ref() } {
            adapter = a.Next;
            let mut unicast = if a.OperStatus == IfOperStatusUp { a.FirstUnicastAddress.cast_const() } else { std::ptr::null() };
            while let Some(u) = unsafe { unicast.as_ref() } {
                unicast = u.Next;
                let Some(sa) = (unsafe { u.Address.lpSockaddr.as_ref() }).filter(|s| s.sa_family == AF_INET) else { continue };
                let v4 = unsafe { &*std::ptr::from_ref(sa).cast::<SOCKADDR_IN>() };
                let lan = Lan { ip: Ipv4Addr::from(unsafe { v4.sin_addr.S_un.S_addr }.to_ne_bytes()), prefix: u.OnLinkPrefixLength };
                if usable(lan.ip) && !out.contains(&lan) {
                    out.push(lan);
                }
            }
        }
        return out;
    }
    Vec::new()
}

#[cfg(not(windows))]
pub fn lans() -> Vec<Lan> {
    Vec::new()
}
