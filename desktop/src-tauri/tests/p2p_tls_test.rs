//! 直连的证书和握手（docs/design/降级状态机.md §4.1）。两端在内存里握手，查的是同一套校验器：
//! 伪造、过期、已吊销、不在地址表里、不是要找的那台，都连不上。
#![cfg(windows)] // 密钥用 DPAPI 保存

mod p2p_support;

use std::sync::Arc;

use im_desktop::plugins::p2p::der;
use im_desktop::plugins::p2p::identity::Identity;
use im_desktop::plugins::p2p::tls::{client_config, server_config, Chain, Trust, GRACE_SECS};
use im_desktop::plugins::p2p::{now_secs, PeerRef};
use p2p_support::{peer, serial_hex, Leaf, TestCa, DAY};
use rustls::pki_types::{pem::PemObject, CertificateDer, ServerName};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio_rustls::{TlsAcceptor, TlsConnector};

fn trust(peers: &[&PeerRef], revoked: &[String]) -> Arc<Trust> {
    let t = Trust::default();
    t.set(peers.iter().map(|p| (*p).clone()).collect(), revoked.to_vec());
    Arc::new(t)
}

/// 两端握手，再各发一个字节：TLS 1.3 里主动的一方先完成握手，要等到读的时候才知道对方拒绝。
/// 返回（主动方的错误，被动方的错误）。
fn handshake(client: (&Identity, &Arc<Trust>), server: (&Identity, &Arc<Trust>), to: &PeerRef) -> (Option<String>, Option<String>) {
    let cc = client_config(client.0, client.1, to.clone()).unwrap();
    let sc = server_config(server.0, server.1).unwrap();
    let (a, b) = tokio::io::duplex(64 * 1024);
    let dial = async {
        let mut s = TlsConnector::from(cc).connect(ServerName::try_from("im.invalid").unwrap(), a).await?;
        s.write_all(b"a").await?;
        s.flush().await?;
        s.read_u8().await
    };
    let accept = async {
        let mut s = TlsAcceptor::from(sc).accept(b).await?;
        s.write_all(b"b").await?;
        s.flush().await?;
        s.read_u8().await
    };
    let rt = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
    let (x, y) = rt.block_on(async {
        let server = tokio::spawn(accept);
        (dial.await, server.await.unwrap())
    });
    (x.err().map(|e| e.to_string()), y.err().map(|e| e.to_string()))
}

fn blocked(r: &(Option<String>, Option<String>), who: usize, why: &str) {
    let text = if who == 0 { &r.0 } else { &r.1 };
    assert!(text.as_ref().is_some_and(|t| t.contains(why)), "应由{}以 {why} 拒绝：{r:?}", ["主动方", "被动方"][who]);
    assert!(r.0.is_some() && r.1.is_some(), "两边都不该连上：{r:?}");
}

#[test]
fn only_trusted_devices_can_connect() {
    let (a, b, c) = (peer(9, "dv_a"), peer(17, "dv_b"), peer(23, "dv_c"));
    let ca = TestCa::new();
    let (ia, ib) = (ca.identity("a", &a, 1), ca.identity("b", &b, 2));
    let all = trust(&[&a, &b, &c], &[]);
    assert_eq!(handshake((&ia, &all), (&ib, &all), &b), (None, None));

    // 同名的另一套 CA 签的证书：主动、被动都连不上
    let fake = TestCa::new();
    let forged_a = fake.identity("fa", &a, 1);
    blocked(&handshake((&forged_a, &all), (&ib, &all), &b), 0, "invalid peer certificate");
    let mut only_leaf = fake.identity("fa2", &a, 1);
    only_leaf.cert.as_mut().unwrap().root = CertificateDer::from(ca.root.clone()); // 自己认真的根，但出示的是假证书
    blocked(&handshake((&only_leaf, &all), (&ib, &all), &b), 1, "invalid peer certificate");
    let mut forged_b = fake.identity("fb", &b, 2);
    forged_b.cert.as_mut().unwrap().root = CertificateDer::from(ca.root.clone());
    blocked(&handshake((&ia, &all), (&forged_b, &all), &b), 0, "invalid peer certificate");

    // 已吊销：谁手里的列表里有对方，谁就拒绝；大小写不影响
    let no_a = trust(&[&a, &b], &[serial_hex(1).to_uppercase()]);
    blocked(&handshake((&ia, &all), (&ib, &no_a), &b), 1, "Revoked");
    let no_b = trust(&[&a, &b], &[serial_hex(2)]);
    blocked(&handshake((&ia, &no_b), (&ib, &all), &b), 0, "Revoked");

    // 证书是真的，但不在地址表里；或者连上的不是要找的那台
    blocked(&handshake((&ia, &all), (&ib, &trust(&[&b], &[])), &b), 1, "ApplicationVerificationFailure");
    blocked(&handshake((&ia, &all), (&ib, &all), &c), 0, "NotValidForName");
}

#[test]
fn rejects_unfit_certificates() {
    let (a, b) = (peer(9, "dv_a"), peer(17, "dv_b"));
    let ca = TestCa::new();
    let ib = ca.identity("b2", &b, 2);
    let all = trust(&[&a, &b], &[]);
    let good = Leaf::of(&a, 1);
    let try_leaf = |name: &str, leaf: Leaf| handshake((&ca.rogue(name, &a, &leaf), &all), (&ib, &all), &b);
    let now = now_secs();

    // 过期不超过 3 天的还能用，超过就不行；没到生效时间的也不行
    assert_eq!(try_leaf("late", Leaf { not_after: now - GRACE_SECS + 600, not_before: now - 8 * DAY, ..good.clone() }), (None, None));
    blocked(&try_leaf("old", Leaf { not_after: now - GRACE_SECS - 600, not_before: now - 9 * DAY, ..good.clone() }), 1, "expired");
    blocked(&try_leaf("early", Leaf { not_before: now + DAY, ..good.clone() }), 1, "not valid yet");
    // 过期的证书也照样查吊销
    let late = ca.rogue("late2", &a, &Leaf { not_after: now - DAY, not_before: now - 8 * DAY, ..good.clone() });
    blocked(&handshake((&late, &all), (&ib, &trust(&[&a, &b], &[serial_hex(1)])), &b), 1, "Revoked");

    // 用途缺一项
    blocked(&try_leaf("eku1", Leaf { server_auth: false, ..good.clone() }), 1, "invalid peer certificate");
    blocked(&try_leaf("eku2", Leaf { client_auth: false, ..good.clone() }), 1, "invalid peer certificate");
    // SAN 里必须正好一个用户、一个设备
    let uris = |list: &[&str]| Leaf { uris: list.iter().map(|s| s.to_string()).collect(), ..good.clone() };
    blocked(&try_leaf("san1", uris(&["urn:im:user:9", "urn:im:user:1", "urn:im:device:dv_a"])), 1, "BadEncoding");
    blocked(&try_leaf("san2", uris(&["urn:im:user:9"])), 1, "BadEncoding");
    blocked(&try_leaf("san3", uris(&["urn:im:user:9x", "urn:im:device:dv_a"])), 1, "BadEncoding");
}

/// 样本（来历见 p2p_cert_test.rs）是服务端代码签的：证书链这里也通得过，少了设备 CA 不行。
#[test]
fn accepts_go_issued_chain() {
    let f: serde_json::Value = serde_json::from_str(include_str!("fixtures/device-cert.json")).unwrap();
    let part = |k: &str| CertificateDer::from_pem_slice(f[k].as_str().unwrap().as_bytes()).unwrap();
    let (cert, chain) = (part("cert"), Chain::new(&part("root_pem")).unwrap());
    let at = der::cert_info(&cert).unwrap().not_after - DAY;
    assert_eq!(chain.check(&cert, &[part("device_ca_pem")], at).unwrap().peer.user_id, 17);
    assert!(chain.check(&cert, &[], at).is_err());
}
