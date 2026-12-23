//! 直连端点：在本机回环地址上起几个端点互相收发（docs/design/降级状态机.md §4、§7、§3）。
#![cfg(windows)]

mod p2p_support;

use std::io::Write;
use std::sync::Arc;

use im_desktop::plugins::p2p::conn::Fail;
use im_desktop::plugins::p2p::discover::{beacon_gap, hello, lans, parse_hello, usable, Lan};
use im_desktop::plugins::p2p::files::{part_of, CHUNK};
use im_desktop::plugins::p2p::PeerRef;
use p2p_support::peer::{bytes, run, target, until, Peer};
use p2p_support::{peer, temp_dir, TestCa};
use serde_json::json;
use tokio::net::UdpSocket;

async fn pair(ca: &TestCa, name: &str) -> (Peer, Peer) {
    let (a, b) = (peer(9, "dv_a"), peer(17, "dv_b"));
    let pa = Peer::start(ca.identity(&format!("{name}-a"), &a, 1)).await;
    let pb = Peer::start(ca.identity(&format!("{name}-b"), &b, 2)).await;
    trust(&[&pa, &pb]);
    (pa, pb)
}

fn trust(nodes: &[&Peer]) {
    let peers: Vec<PeerRef> = nodes.iter().map(|p| p.me.clone()).collect();
    for p in nodes {
        p.node.set_trust(peers.clone(), vec![]);
    }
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
        let part = part_of(&file.path);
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
        assert_eq!((r, steps), (Ok(()), vec![have, have + CHUNK, have + 2 * CHUNK, data.len() as u64]));
        assert!(std::fs::read(&dst).unwrap() == data && !part.exists());

        // 没收完的部分内容不对：校验不过，删掉重取一遍
        std::fs::write(&part, vec![7; CHUNK as usize]).unwrap();
        let (r, steps) = fetch(file.clone()).await;
        assert_eq!((r, steps.iter().filter(|n| **n == 0).count()), (Ok(()), 1));
        assert!(std::fs::read(&dst).unwrap() == data);
        // 比整个文件还长：不是它的，从头来
        std::fs::write(&part, vec![7; data.len() + 1]).unwrap();
        let (r, steps) = fetch(file.clone()).await;
        assert_eq!((r, steps[0]), (Ok(()), 0));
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
        assert_eq!(fetch(empty).await.0, Ok(()));
        assert_eq!(std::fs::read(&dst).unwrap().len(), 0);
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
    assert!(lans().iter().all(|l| usable(l.ip) && l.prefix > 0 && l.prefix <= 32), "{:?}", lans());
}
