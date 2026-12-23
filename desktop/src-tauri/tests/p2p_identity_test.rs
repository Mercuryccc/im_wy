//! 设备密钥和证书的保存：DPAPI 加密、每个账号一份；对不上的证书装不上；退出登录删证书、留密钥。
#![cfg(windows)]

mod p2p_support;

use im_desktop::plugins::p2p::commands::{inbox_file, prune_inbox, split_named};
use im_desktop::plugins::p2p::conn::Fail;
use im_desktop::plugins::p2p::der;
use im_desktop::plugins::p2p::discover::LanInfo;
use im_desktop::plugins::p2p::files::Fetch;
use im_desktop::plugins::p2p::identity::{Identity, InstallCert};
use im_desktop::plugins::p2p::keys::Keys;
use im_desktop::plugins::p2p::node::{Event, From, Target};
use p2p_support::{peer, serial_hex, temp_dir, Leaf, TestCa};
use serde_json::json;

#[test]
fn identity_is_kept_encrypted_per_account() {
    let (me, ca) = (peer(9, "dv_a"), TestCa::new());
    let dir = temp_dir("keep");
    let mut id = Identity::open(&dir, me.clone());
    assert!(id.cert.is_none() && id.keys().is_none());
    id.csr().unwrap();
    let (key, pkcs8) = (id.keys().unwrap().public_key().to_vec(), id.keys().unwrap().pkcs8().to_vec());
    let blob = std::fs::read(dir.join("p2p.key")).unwrap();
    assert!(!blob.windows(32).any(|w| pkcs8.windows(32).any(|k| k == w)), "私钥落了明文");
    let done = id.install(&ca.install_cert(&ca.issue(&key, &Leaf::of(&me, 7)))).unwrap();
    assert_eq!((done.user_id, done.device_id.as_str(), done.serial.as_str()), (9, "dv_a", serial_hex(7).as_str()));

    // 再打开：密钥和证书都还在，再申请用的是同一把密钥；换了终端标识的证书不用
    let mut again = Identity::open(&dir, me.clone());
    assert_eq!(again.cert.as_ref().unwrap().summary(), done);
    again.csr().unwrap();
    assert_eq!(again.keys().unwrap().public_key(), key);
    assert!(Identity::open(&dir, peer(9, "dv_other")).cert.is_none());

    // 别人的证书、别的密钥的证书、别的 CA 的链，都装不上
    let other = Keys::generate().unwrap();
    assert!(again.install(&ca.install_cert(&ca.issue(&key, &Leaf::of(&peer(8, "dv_a"), 7)))).unwrap_err().contains("不是这台终端"));
    assert!(again.install(&ca.install_cert(&ca.issue(other.public_key(), &Leaf::of(&me, 7)))).unwrap_err().contains("对不上"));
    let mixed = InstallCert { root_pem: der::pem("CERTIFICATE", &TestCa::new().root), ..ca.install_cert(&ca.issue(&key, &Leaf::of(&me, 7))) };
    assert!(again.install(&mixed).unwrap_err().contains("通不过校验"));
    assert_eq!(again.cert.as_ref().unwrap().summary(), done, "装不上时原来的还在");

    // 退出登录：删证书、留密钥。文件坏了当作没有
    again.forget().unwrap();
    let mut third = Identity::open(&dir, me.clone());
    assert!(third.cert.is_none());
    assert_eq!(third.keys().unwrap().public_key(), key);
    std::fs::write(dir.join("p2p.key"), b"broken").unwrap();
    third = Identity::open(&dir, me);
    assert!(third.keys().is_none());
    third.csr().unwrap();
    assert_ne!(third.keys().unwrap().public_key(), key);
}

/// 和 web/apps/client/src/desktop/p2p.ts、@im/core 的 link.ts 约定的形状。
#[test]
fn events_and_arguments_match_the_front_end() {
    let me = peer(17, "dv_b");
    let from = From { peer: me.clone(), serial: "4a".into() };
    let request = Event::Request { id: 3, from, t: "p2p.msg".into(), d: json!({ "raw": "", "sig": "" }), verified: Some(false) };
    let shape = json!({ "id": 3, "from": { "user_id": 17, "device_id": "dv_b", "serial": "4a" }, "t": "p2p.msg", "d": { "raw": "", "sig": "" }, "verified": false });
    assert_eq!(serde_json::to_value(request).unwrap(), shape);
    let sighting = Event::Sighting { peer: me.clone(), addr: "10.1.2.3:47100".into() };
    assert_eq!(serde_json::to_value(sighting).unwrap(), json!({ "user_id": 17, "device_id": "dv_b", "addr": "10.1.2.3:47100" }));

    let to: Target = serde_json::from_value(json!({ "user_id": 17, "device_id": "dv_b", "addrs": ["10.1.2.3:47100"], "extra": 1 })).unwrap();
    assert_eq!((to.peer, to.addrs.len()), (me, 1));
    let file: Fetch = serde_json::from_value(json!({ "conv_id": 5, "msg_id": "m", "size": 9, "sha256": "aa", "path": "C:/x" })).unwrap();
    assert_eq!((file.conv_id, file.size), (5, 9));
    assert_eq!(serde_json::to_value(LanInfo { lan_addrs: vec!["10.1.2.3".into()], p2p_port: 47100 }).unwrap(), json!({ "lan_addrs": ["10.1.2.3"], "p2p_port": 47100 }));
    assert_eq!(String::from(Fail::Code("not_member".into())), "p2p:not_member");
}

#[test]
fn inbox_only_takes_plain_names() {
    let dir = temp_dir("inbox");
    let ok = inbox_file(&dir, "0194a3b4-77aa-7b10-9c21-d3e4f5a6b702.png").unwrap();
    assert!(ok.starts_with(dir.join("direct")) && ok.parent().unwrap().is_dir());
    for bad in ["", "..", "../a.png", "..\\a.png", "a/b.png", "C:x.png", "a.png:ads", ".hidden", "a.", "a b.png", "a\0.png", &"x".repeat(201)] {
        assert!(inbox_file(&dir, bad).is_err(), "{bad:?}");
    }
    assert_eq!(split_named(b"\x05a.pngDATA"), Some(("a.png", &b"DATA"[..])));
    assert_eq!(split_named(b"\x00"), Some(("", &b""[..])));
    assert!(split_named(b"").is_none() && split_named(b"\x09a.png").is_none() && split_named(b"\x01\xff").is_none());
}

#[test]
fn 保留期到了只删收件目录里的旧文件() {
    let dir = std::env::temp_dir().join(format!("im-p2p-prune-{}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    assert_eq!(prune_inbox(&dir, u64::MAX / 2), Ok(0), "还没有收件目录");
    let (old, new) = (inbox_file(&dir, "old.png").unwrap(), inbox_file(&dir, "new.png").unwrap());
    let outside = dir.join("local.db");
    let day = std::time::Duration::from_secs(86_400);
    let now = std::time::SystemTime::now();
    for (path, at) in [(&old, now - day * 30), (&new, now), (&outside, now - day * 30)] {
        let file = std::fs::File::create(path).unwrap();
        file.set_modified(at).unwrap();
    }
    let before = (now - day * 7).duration_since(std::time::UNIX_EPOCH).unwrap().as_millis() as u64;
    assert_eq!(prune_inbox(&dir, before), Ok(1));
    assert!(!old.exists() && new.exists() && outside.exists());
    std::fs::remove_dir_all(&dir).unwrap();
}
