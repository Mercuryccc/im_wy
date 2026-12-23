//! 直连端点：在本机回环地址上起几个端点互相收发（docs/design/降级状态机.md §4、§7、§3）。
#![cfg(windows)]

mod p2p_support;

use std::io::Write;
use std::path::Path;
use std::sync::Arc;
use std::time::{Duration, Instant};

use im_desktop::plugins::p2p::conn::{encode, read_frame, Fail};
use im_desktop::plugins::p2p::discover::{beacon_gap, hello, lans, parse_hello, usable, worth_trying, Lan};
use im_desktop::plugins::p2p::files::{part_of, CHUNK};
use im_desktop::plugins::p2p::tls::client_config;
use im_desktop::plugins::p2p::PeerRef;
use p2p_support::peer::{bytes, run, target, until, Gate, Peer};
use p2p_support::{peer, public_key, serial_hex, temp_dir, Leaf, TestCa};
use rustls::pki_types::ServerName;
use serde_json::json;
use tokio::net::{TcpListener, TcpSocket, TcpStream, UdpSocket};

async fn pair(ca: &TestCa, name: &str) -> (Peer, Peer) {
    let (a, b) = (peer(9, "dv_a"), peer(17, "dv_b"));
    let pa = Peer::start(ca.identity(&format!("{name}-a"), &a, 1)).await;
    let pb = Peer::start(ca.identity(&format!("{name}-b"), &b, 2)).await;
    trust(&[&pa, &pb], &[]);
    (pa, pb)
}

fn trust(nodes: &[&Peer], revoked: &[u8]) {
    let peers: Vec<PeerRef> = nodes.iter().map(|p| p.me.clone()).collect();
    for p in nodes {
        p.node.set_trust(peers.clone(), revoked.iter().map(|s| serial_hex(*s)).collect());
    }
}

#[test]
fn messages_go_both_ways_on_one_connection() {
    run(async {
        let (a, b) = pair(&TestCa::new(), "both").await;
        assert_eq!(a.send(&b.target(), "你好").await.unwrap()["id"], "ok");
        // 对方回话用的是同一条连接：给一个连不上的地址也发得出去
        until("对方也有连接", || b.node.pool.get(&a.me).is_some()).await;
        b.send(&target(&a.me, "127.0.0.1:1".parse().unwrap()), "收到").await.unwrap();
        assert_eq!((a.node.pool.len(), b.node.pool.len()), (1, 1));
        let got = b.got.lock().unwrap().clone();
        assert_eq!((got.len(), &got[0].0, got[0].2), (1, &a.me, Some(true)));
        assert_eq!(a.got.lock().unwrap()[0].0, b.me);

        // 内容被改过的，签名对不上；格式不对的也一样
        let mut fake = a.message("转账 100");
        fake["raw"] = a.message("转账 900")["raw"].clone();
        for d in [fake, json!({ "raw": "??", "sig": 1 }), json!(null)] {
            assert_eq!(a.node.request(&b.target(), "p2p.msg", &d).await, Err(Fail::Code("bad_signature".into())));
        }
        assert_eq!(a.node.request(&b.target(), "p2p.other", &json!({})).await, Err(Fail::Code("unknown_type".into())));
        assert_eq!(b.got.lock().unwrap().iter().filter(|g| g.2 == Some(true)).count(), 1);
    });
}

#[test]
fn both_dialing_at_once_leaves_one_connection() {
    run(async {
        let (a, b) = pair(&TestCa::new(), "race").await;
        for i in 0..5 {
            let text = format!("第 {i} 轮");
            let (x, y) = (a.target(), b.target());
            let (node, to, d) = (a.node.clone(), y.clone(), a.message(&text));
            let other = tokio::spawn(async move { node.request(&to, "p2p.msg", &d).await });
            let (r2, r1) = (b.send(&x, &text).await, other.await.unwrap());
            assert!(r1.is_ok() && r2.is_ok(), "{r1:?} {r2:?}");
            // 两边留下的是同一条：a 发起的那条
            until("a 有可用的", || a.node.pool.get(&b.me).is_some()).await;
            a.send(&y, "再发").await.unwrap();
            b.send(&x, "再发").await.unwrap();
        }
        assert_eq!(a.got.lock().unwrap().len(), 10);
        assert_eq!(b.got.lock().unwrap().len(), 10);
    });
}

#[test]
fn revoked_peer_is_cut_off_at_once() {
    run(async {
        let ca = TestCa::new();
        let (a, b) = pair(&ca, "revoke").await;
        a.send(&b.target(), "吊销之前").await.unwrap();
        until("b 有连接", || b.node.pool.len() == 1).await;
        // 只有 b 收到新的吊销列表：已经建好的连接马上断开，再连也连不上
        b.node.set_trust(vec![a.me.clone(), b.me.clone()], vec![serial_hex(1)]);
        assert_eq!(b.node.pool.len(), 0);
        assert!(!a.send(&b.target(), "吊销之后").await.unwrap_err().starts_with("p2p:"));
        assert!(b.send(&a.target(), "发给被吊销的").await.is_err());
        assert_eq!(b.got.lock().unwrap().len(), 1);

        // 假冒的：地址表里有它冒充的人，但证书是另一套 CA 签的
        let forged = Peer::start(TestCa::new().identity("revoke-f", &peer(9, "dv_a"), 5)).await;
        forged.node.set_trust(vec![b.me.clone()], vec![]);
        assert!(forged.send(&b.target(), "冒充").await.is_err());
        assert!(b.send(&target(&peer(9, "dv_a"), forged.addr), "发错人").await.is_err());
        assert_eq!((b.got.lock().unwrap().len(), forged.got.lock().unwrap().len()), (1, 0));

        // 退出登录：连接断开，也不再接受新的；重新登录后又能用
        b.node.set_trust(vec![a.me.clone(), b.me.clone()], vec![]);
        a.send(&b.target(), "恢复").await.unwrap();
        b.node.close(false).unwrap();
        assert!(a.send(&b.target(), "已退出").await.is_err());
        assert_eq!(b.node.request(&a.target(), "p2p.msg", &json!({})).await, Err(Fail::Net("还没有登录".into())));
        b.node.set_identity(Some(ca.identity("revoke-b2", &b.me, 3)));
        a.send(&b.target(), "又登录了").await.unwrap();
    });
}

#[test]
fn files_resume_and_are_checked() {
    run(async {
        let (a, b) = pair(&TestCa::new(), "files").await;
        let dir = temp_dir("files-data");
        let (src, dst) = (dir.join("源 文件.bin"), dir.join("收到/目标.bin"));
        let data = bytes(3 * CHUNK as usize + 1234);
        std::fs::write(&src, &data).unwrap();
        let file = b.share("m1", &src, &dst);
        let part = part_of(&file);
        let fetch = |f| {
            let (node, to, steps) = (a.node.clone(), b.target(), Arc::new(std::sync::Mutex::new(Vec::new())));
            async move {
                let s = steps.clone();
                let r = node.fetch(&to, &f, move |n| s.lock().unwrap().push(n)).await;
                let steps = steps.lock().unwrap().clone();
                (r, steps)
            }
        };

        // 上次收了一块零 100 字节：从那里接着取
        let have = CHUNK + 100;
        std::fs::create_dir_all(dst.parent().unwrap()).unwrap();
        std::fs::write(&part, &data[..have as usize]).unwrap();
        let (r, steps) = fetch(file.clone()).await;
        assert_eq!((r, steps), (Ok(file.path.clone()), vec![have, have + CHUNK, have + 2 * CHUNK, data.len() as u64]));
        assert!(std::fs::read(&dst).unwrap() == data && !part.exists());

        // 没收完的部分内容不对：校验不过，删掉重取一遍
        std::fs::remove_file(&dst).unwrap();
        std::fs::write(&part, vec![7; CHUNK as usize]).unwrap();
        let (r, steps) = fetch(file.clone()).await;
        assert_eq!((r, steps.iter().filter(|n| **n == 0).count()), (Ok(file.path.clone()), 1));
        assert!(std::fs::read(&dst).unwrap() == data);
        // 比整个文件还长：不是它的，从头来
        std::fs::remove_file(&dst).unwrap();
        std::fs::write(&part, vec![7; data.len() + 1]).unwrap();
        let (r, steps) = fetch(file.clone()).await;
        assert_eq!((r, steps[0]), (Ok(file.path.clone()), 0));
        assert!(std::fs::read(&dst).unwrap() == data);

        // 源文件内容变了、大小没变：两次都对不上，不留下错的文件
        std::fs::remove_file(&dst).unwrap();
        std::fs::write(&src, vec![1; data.len()]).unwrap();
        assert_eq!(fetch(file.clone()).await.0, Err(Fail::Code("hash_mismatch".into())));
        assert!(!dst.exists() && !part.exists());
        // 大小变了、文件没了
        std::fs::File::options().append(true).open(&src).unwrap().write_all(b"x").unwrap();
        assert_eq!(fetch(file.clone()).await.0, Err(Fail::Code("file_gone".into())));
        std::fs::remove_file(&src).unwrap();
        assert_eq!(fetch(file.clone()).await.0, Err(Fail::Code("file_gone".into())));

        // 界面没答应给的、校验值和消息里不一致的，都说没有；范围不对的不给
        let mut other = file.clone();
        other.msg_id = "m2".into();
        assert_eq!(fetch(other).await.0, Err(Fail::Code("not_found".into())));
        let mut other = file.clone();
        other.sha256 = "00".repeat(32);
        assert_eq!(fetch(other).await.0, Err(Fail::Code("not_found".into())));
        for (offset, length) in [(file.size, 1), (0, 0), (0, CHUNK + 1)] {
            let d = json!({ "conv_id": 1, "msg_id": "m1", "sha256": file.sha256, "offset": offset, "length": length });
            assert_eq!(a.node.request(&b.target(), "p2p.file", &d).await, Err(Fail::Code("bad_format".into())), "{offset} {length}");
        }
        // 空文件
        std::fs::write(&src, b"").unwrap();
        let empty = b.share("m3", &src, &dst);
        assert!(fetch(empty).await.0.is_ok());
        assert_eq!(std::fs::read(&dst).unwrap().len(), 0);
    });
}

#[test]
fn broken_frames_and_silent_peers() {
    run(async {
        let ca = TestCa::new();
        let (a, b) = pair(&ca, "frames").await;
        // 直接用 TLS 连上去发坏帧：超过 1 MB、不是 JSON、没有 id，都断开
        let id = ca.identity("frames-raw", &a.me, 1);
        for bad in [vec![0x00, 0x10, 0x00, 0x01], [&[0, 0, 0, 3][..], b"abc"].concat(), encode(&json!({ "t": "p2p.msg" })).unwrap()] {
            let tcp = TcpStream::connect(b.addr).await.unwrap();
            let config = client_config(&id, &a.node.trust, b.me.clone()).unwrap();
            let mut tls = tokio_rustls::TlsConnector::from(config).connect(ServerName::try_from("im.invalid").unwrap(), tcp).await.unwrap();
            tokio::io::AsyncWriteExt::write_all(&mut tls, &bad).await.unwrap();
            tokio::io::AsyncWriteExt::flush(&mut tls).await.unwrap();
            assert!(read_frame(&mut tls).await.is_err());
        }
        until("坏连接都关了", || b.node.pool.is_empty()).await;

        // 对方的界面一直不处理：对方自己回“暂时处理不了”，连接还在
        let start = Instant::now();
        let slow = json!({ "raw": "c2xvdw==", "sig": "" });
        assert_eq!(a.node.request(&b.target(), "p2p.msg", &slow).await, Err(Fail::Code("busy".into())));
        assert!(start.elapsed() > Duration::from_secs(11) && start.elapsed() < Duration::from_secs(14), "{:?}", start.elapsed());
        assert_eq!(a.node.pool.len(), 1);
        // 连得上端口、但不会 TLS 的：5 秒内放弃
        let dead = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let start = Instant::now();
        assert!(a.send(&target(&peer(17, "dv_x"), dead.local_addr().unwrap()), "x").await.unwrap_err().contains("超时"));
        assert!(start.elapsed() < Duration::from_secs(6));
        // 第一个地址不通时用下一个
        let mut to = b.target();
        to.addrs.insert(0, "127.0.0.1:1".into());
        a.node.pool.check(|_| false);
        a.send(&to, "换个地址").await.unwrap();
    });
}

#[test]
fn discovers_known_devices_only() {
    run(async {
        let (a, b) = pair(&TestCa::new(), "udp").await;
        let bind = || async { Arc::new(UdpSocket::bind("127.0.0.1:0").await.unwrap()) };
        let (sa, sb) = (bind().await, bind().await);
        let to = sb.local_addr().unwrap();
        tokio::spawn(b.node.clone().hear(sb));
        // 地址表里没有的、自己发的、格式不对的、太长的都不算
        let long = hello(&peer(9, &"x".repeat(600)), 1);
        for junk in [hello(&peer(99, "dv_z"), 47100), hello(&b.me, 47100), b"{}".to_vec(), vec![0xff; 40], long, vec![b'1'; 2000]] {
            sa.send_to(&junk, to).await.unwrap();
        }
        let beacon = tokio::spawn(a.node.clone().beacon(sa, a.addr.port(), move || vec![to]));
        until("看到 a", || !b.seen.lock().unwrap().is_empty()).await;
        beacon.abort();
        assert_eq!(*b.seen.lock().unwrap(), [(a.me.clone(), a.addr.to_string())]);

        // 试连：通的、不通的、没有地址的，以及已经有连接的
        let gone = target(&peer(17, "dv_gone"), "127.0.0.1:1".parse().unwrap());
        let mut none = gone.clone();
        (none.peer.device_id, none.addrs) = ("dv_none".into(), vec!["乱写".into()]);
        assert_eq!(b.node.probe(vec![gone.clone(), none, a.target()]).await, ["dv_a"]);
        // 第一个地址的数据包被丢掉、一直没有回音（TEST-NET 地址），后面的照样试到
        let mut late = a.target();
        late.addrs.insert(0, "192.0.2.1:47100".into());
        assert_eq!(b.node.probe(vec![late]).await, ["dv_a"]);
        b.send(&a.target(), "连上").await.unwrap();
        assert_eq!(b.node.probe(vec![target(&a.me, "127.0.0.1:1".parse().unwrap()), gone]).await, ["dv_a"]);
    });
}

#[test]
fn lan_addresses_and_beacon_schedule() {
    let gaps: Vec<u64> = (1..=8).map(|n| beacon_gap(n).as_secs()).collect();
    assert_eq!(gaps, [10, 10, 10, 10, 10, 60, 60, 60]); // 第 0、10…50 秒各一次，之后每 60 秒
    assert_eq!(parse_hello(&hello(&peer(9, "dv_a"), 47100)), Some((peer(9, "dv_a"), 47100)));
    for (ip, prefix, out) in [("10.1.20.37", 24, "10.1.20.255"), ("172.16.5.9", 22, "172.16.7.255"), ("10.0.0.1", 32, "10.0.0.1"), ("10.0.0.1", 0, "255.255.255.255")] {
        assert_eq!(Lan { ip: ip.parse().unwrap(), prefix }.broadcast().to_string(), out);
    }
    assert!(!usable("127.0.0.1".parse().unwrap()) && !usable("169.254.3.4".parse().unwrap()) && usable("10.1.2.3".parse().unwrap()));
    // 两台电脑都有的虚拟网卡地址：连上的是本机自己，不试
    let own = Lan { ip: "192.168.56.1".parse().unwrap(), prefix: 24 };
    let addrs = ["192.168.56.1:47100", "乱写", "10.1.30.12:47100"].map(String::from);
    assert_eq!(worth_trying(&addrs, &[own]), ["10.1.30.12:47100".parse().unwrap()]);
    assert!(lans().iter().all(|l| usable(l.ip) && l.prefix > 0 && l.prefix <= 32), "{:?}", lans());
}

#[test]
fn local_write_errors_are_not_network_errors() {
    run(async {
        let (a, b) = pair(&TestCa::new(), "write").await;
        let dir = temp_dir("write-data");
        let src = dir.join("源.bin");
        std::fs::write(&src, bytes(2000)).unwrap();
        // 保存位置的上一级是个文件：建不了目录
        std::fs::write(dir.join("挡着"), b"x").unwrap();
        let bad = b.share("m1", &src, &dir.join("挡着/收.bin"));
        let failed = Err(Fail::Code("write_failed".into()));
        assert_eq!(a.node.fetch(&b.target(), &bad, |_| ()).await, failed);
        // 目标正被别的程序独占打开：改不了名
        let dst = dir.join("收.bin");
        let open = std::os::windows::fs::OpenOptionsExt::share_mode(std::fs::File::options().create(true).truncate(true).write(true), 0).open(&dst).unwrap();
        let file = b.share("m1", &src, &dst);
        assert_eq!(a.node.fetch(&b.target(), &file, |_| ()).await, failed);
        drop(open);
        // 消息 ID 里带路径的不收
        let mut out = file.clone();
        out.msg_id = "../m1".into();
        assert_eq!(a.node.fetch(&b.target(), &out, |_| ()).await, Err(Fail::Code("bad_format".into())));

        // 收的时候那里多出一个别的文件：不覆盖，换个名字
        std::fs::remove_file(&dst).unwrap();
        let (node, to, f, d) = (a.node.clone(), b.target(), file.clone(), dst.clone());
        let saved = node.fetch(&to, &f, move |n| if n > 0 { std::fs::write(&d, "别的文件").unwrap() }).await.unwrap();
        assert_eq!(Path::new(&saved), dir.join("收 (2).bin"));
        assert_eq!((std::fs::read(&saved).unwrap().len(), std::fs::read_to_string(&dst).unwrap()), (2000, "别的文件".into()));
    });
}

#[test]
fn renewed_certificate_is_used_at_once() {
    run(async {
        let ca = TestCa::new();
        let (a, b) = pair(&ca, "renew").await;
        a.send(&b.target(), "续期前").await.unwrap();
        let old = a.node.pool.get(&b.me).unwrap();
        let cert = ca.issue(&public_key(&a.node.csr().unwrap()), &Leaf::of(&a.me, 7));
        a.node.install(&ca.install_cert(&cert)).unwrap();
        a.send(&b.target(), "续期后").await.unwrap();
        assert_eq!(*b.serials.lock().unwrap(), [serial_hex(1), serial_hex(7)]);
        assert!(!old.closed(), "旧连接先答完收到的请求再关");
    });
}

#[test]
fn dead_connections_are_replaced() {
    run(async {
        let ca = TestCa::new();
        let (a, b) = pair(&ca, "dead").await;
        // 对方断电：连接还在，但一直没有回音
        let gate = Gate::start(b.addr).await;
        a.send(&target(&b.me, gate.addr), "断电前").await.unwrap();
        gate.freeze();
        let start = Instant::now();
        a.send(&b.target(), "换了地址").await.unwrap();
        assert!(start.elapsed() < Duration::from_secs(18), "{:?}", start.elapsed());

        // 对方换了网络后重新连过来，a 这边还不知道旧的断了：用新的这条，不因为旧的是 a 发起的就留旧的
        a.node.pool.check(|_| false);
        let gate = Gate::start(b.addr).await;
        a.send(&target(&b.me, gate.addr), "换网络前").await.unwrap();
        let old = a.node.pool.get(&b.me).unwrap();
        gate.freeze();
        tokio::time::sleep(Duration::from_secs(5)).await;
        b.node.pool.check(|_| false);
        b.send(&a.target(), "我回来了").await.unwrap();
        until("换成新的", || a.node.pool.get(&b.me).is_some_and(|c| !Arc::ptr_eq(&c, &old))).await;
    });
}

#[test]
fn silent_strangers_cannot_use_up_the_slots() {
    run(async {
        let (a, b) = pair(&TestCa::new(), "flood").await;
        let start = Instant::now();
        let mut held = Vec::new();
        let mut hold = async |from: &str, n| {
            for _ in 0..n {
                let s = TcpSocket::new_v4().unwrap();
                s.bind(format!("{from}:0").parse().unwrap()).unwrap();
                held.push(s.connect(b.addr).await.unwrap());
            }
        };
        // 别的电脑连了 80 条不说话：每个来源只有 4 个名额，不影响 a
        hold("127.0.0.2", 80).await;
        a.send(&b.target(), "照样连得上").await.unwrap();
        // 同一个地址的名额占满了，2 秒内不说话就让出来
        a.node.pool.check(|_| false);
        hold("127.0.0.1", 4).await;
        assert!(a.send(&b.target(), "没有名额").await.is_err());
        tokio::time::sleep(Duration::from_millis(2200)).await;
        a.send(&b.target(), "让出来了").await.unwrap();
        assert!(start.elapsed() < Duration::from_secs(4), "{:?}", start.elapsed());
    });
}
