//! 两个进程之间直连（「验证：降级直连」里能在一台电脑上验证的部分）：测试程序把自己再启动一遍当对方，
//! 证书、密钥各自从磁盘载入，中间只有真的 TCP 和 TLS。跨网段、真的广播、真机停服不在这里。
#![cfg(windows)]

mod p2p_support;

use std::io::{BufRead, BufReader};
use std::net::SocketAddr;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::Duration;

use im_desktop::plugins::p2p::conn::Fail;
use im_desktop::plugins::p2p::files::{part_of, CHUNK};
use im_desktop::plugins::p2p::identity::Identity;
use p2p_support::peer::{bytes, run, target, until, Peer};
use p2p_support::{peer, serial_hex, temp_dir, Leaf, TestCa};

const DIR: &str = "IM_P2P_CHILD_DIR";
const DEVICE: &str = "IM_P2P_CHILD_DEVICE";

/// 对方的进程；丢掉时结束它。
struct Other {
    child: Child,
    addr: SocketAddr,
}

impl Other {
    fn start(dir: &Path, device: &str) -> Other {
        let mut child = Command::new(std::env::current_exe().unwrap())
            .args(["--exact", "other_process", "--ignored", "--nocapture"])
            .env(DIR, dir)
            .env(DEVICE, device)
            .stdout(Stdio::piped())
            .spawn()
            .unwrap();
        let mut lines = BufReader::new(child.stdout.take().unwrap()).lines();
        let addr = lines.find_map(|l| l.unwrap().split_once("listening ").map(|(_, a)| a.parse().unwrap())).unwrap();
        // 一直读着，不然对方写满了会卡住
        std::thread::spawn(move || lines.for_each(drop));
        Other { child, addr }
    }
}

impl Drop for Other {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
    }
}

/// 不单独跑：由下面的测试启动，当对方。
#[test]
#[ignore = "由 two_processes_talk 启动"]
fn other_process() {
    let dir = PathBuf::from(std::env::var(DIR).expect("由 two_processes_talk 启动"));
    let me = peer(17, &std::env::var(DEVICE).unwrap());
    run(async move {
        let id = Identity::open(&dir, me.clone());
        assert!(id.cert.is_some(), "没有读到证书");
        let p = Peer::start(id).await;
        p.node.set_trust(vec![peer(9, "dv_a"), peer(9, "dv_a2"), me], vec![serial_hex(66)]);
        p.share("m1", &dir.join("big.bin"), Path::new("x"));
        println!("listening {}", p.addr);
        // 收到什么就回一条同样多的，证明这边也能主动发
        let back = target(&peer(9, "dv_a"), "127.0.0.1:1".parse().unwrap());
        let mut sent = 0;
        loop {
            tokio::time::sleep(Duration::from_millis(20)).await;
            let n = p.got.lock().unwrap().len();
            while sent < n {
                sent += 1;
                let _ = p.send(&back, &format!("回执 {sent}")).await;
            }
        }
    });
}

/// 装好证书、放好要传的文件，等进程来载入。
fn prepare(ca: &TestCa, name: &str, device: &str, serial: u8, data: &[u8]) -> PathBuf {
    ca.identity(name, &peer(17, device), serial);
    let dir = std::env::temp_dir().join(format!("im-p2p-{}-{name}", std::process::id()));
    std::fs::write(dir.join("big.bin"), data).unwrap();
    dir
}

#[test]
fn two_processes_talk() {
    let ca = TestCa::new();
    let data = bytes(40 * CHUNK as usize + 77);
    let dir = prepare(&ca, "proc-b", "dv_b", 2, &data);
    let other = Other::start(&dir, "dv_b");
    run(async {
        let (a, b) = (peer(9, "dv_a"), peer(17, "dv_b"));
        let me = Peer::start(ca.identity("proc-a", &a, 1)).await;
        me.node.set_trust(vec![a.clone(), b.clone(), peer(17, "dv_f")], vec![]);
        let to = target(&b, other.addr);

        // 双向：发过去有确认，对方从同一条连接发回来，签名都验得过
        me.send(&to, "第一条").await.unwrap();
        until("对方发回来", || !me.got.lock().unwrap().is_empty()).await;
        let first = me.got.lock().unwrap()[0].clone();
        assert_eq!((first.0, first.2), (b.clone(), Some(true)));

        // 伪造的：我方用另一套 CA 的证书；对方用另一套 CA 的证书
        let fake = TestCa::new();
        let bad = Peer::start(fake.identity("proc-fake", &a, 1)).await;
        bad.node.set_trust(vec![b.clone()], vec![]);
        assert!(bad.send(&to, "伪造").await.is_err());
        let fake_dir = prepare(&fake, "proc-f", "dv_f", 3, b"x");
        let forged = Other::start(&fake_dir, "dv_f");
        assert!(me.send(&target(&peer(17, "dv_f"), forged.addr), "发给假的").await.is_err());
        // 已吊销的：证书是真的，对方手里的吊销列表里有
        let revoked = Peer::start(ca.rogue("proc-r", &peer(9, "dv_a2"), &Leaf::of(&peer(9, "dv_a2"), 66))).await;
        revoked.node.set_trust(vec![b.clone()], vec![]);
        assert!(revoked.send(&to, "已吊销").await.is_err());
        // 我方更新吊销列表：已经建好的连接也断开
        me.node.set_trust(vec![a.clone(), b.clone()], vec![serial_hex(2)]);
        assert!(me.node.pool.is_empty() && me.send(&to, "对方已吊销").await.is_err());
        me.node.set_trust(vec![a.clone(), b.clone()], vec![]);

        // 传文件传到一半，对方的进程没了；重新启动后从断开的地方接着传
        let save = temp_dir("proc-save").join("收到.bin");
        let mut file = me.share("m1", &dir.join("big.bin"), &save);
        file.conv_id = 5;
        let got = Arc::new(AtomicU64::new(0));
        let (node, t, f, g) = (me.node.clone(), to.clone(), file.clone(), got.clone());
        let job = tokio::spawn(async move { node.fetch(&t, &f, move |n| g.store(n, Ordering::SeqCst)).await });
        until("传了几块", || got.load(Ordering::SeqCst) >= 3 * CHUNK).await;
        drop(other);
        let cut = job.await.unwrap();
        assert!(matches!(cut, Err(Fail::Net(_) | Fail::Closed)), "{cut:?}");
        let have = std::fs::metadata(part_of(&file.path)).unwrap().len();
        assert!(have >= 3 * CHUNK && have < file.size && !save.exists(), "断开时收了 {have}");

        let again = Other::start(&dir, "dv_b");
        let first = Arc::new(AtomicU64::new(u64::MAX));
        let f1 = first.clone();
        let to = target(&b, again.addr);
        me.node.fetch(&to, &file, move |n| { f1.fetch_min(n, Ordering::SeqCst); }).await.unwrap();
        assert_eq!(first.load(Ordering::SeqCst), have, "应从断开的地方接着传");
        assert!(std::fs::read(&save).unwrap() == data);
        me.send(&to, "重启后").await.unwrap();
    });
}
