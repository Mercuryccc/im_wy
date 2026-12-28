//! 收件目录：直连收到的图片、发出的截图加密存放，保留期按消息时间清理（docs/design/降级状态机.md §7）。
#![cfg(windows)]

mod p2p_support;

use std::io::{Read, Seek, SeekFrom};
use std::path::{Path, PathBuf};
use std::sync::atomic::AtomicBool;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use im_desktop::plugins::files::{hash_file, hash_from, read_at};
use im_desktop::plugins::p2p::commands::{inbox_file, inbox_room, prune_inbox, remove_received};
use im_desktop::plugins::p2p::files::{discard_part, part_of, CHUNK};
use im_desktop::plugins::p2p::vault::Vault;
use im_desktop::plugins::p2p::PeerRef;
use im_desktop::plugins::store::open_account_at;
use p2p_support::peer::{bytes, run, Peer};
use p2p_support::{peer, temp_dir, TestCa};

/// 磁盘上能不能直接看到原文里的一段。
fn leaks(path: &Path, plain: &[u8]) -> bool {
    let disk = std::fs::read(path).unwrap();
    let probe = &plain[..64.min(plain.len())];
    disk.windows(probe.len()).any(|w| w == probe)
}

/// “来自网络”的标记。
fn zone(path: &Path) -> Option<String> {
    std::fs::read_to_string(format!("{}:Zone.Identifier", path.display())).ok()
}

#[test]
fn files_in_the_inbox_are_encrypted() {
    let accounts = temp_dir("vault");
    let account = accounts.join("9");
    let path = inbox_file(&account, "a.png").unwrap();
    let plain_copy = accounts.join("a.png");
    for len in [0, 1, CHUNK as usize - 1, CHUNK as usize, 2 * CHUNK as usize + 77] {
        let data = bytes(len);
        let vault = Vault::in_accounts(&accounts, &path).unwrap().unwrap();
        vault.put(&path, &data).unwrap();
        assert!(len < 64 || !leaks(&path, &data));
        std::fs::write(&plain_copy, &data).unwrap();
        let read = || vault.clone().read(&path).unwrap();
        assert_eq!(read().size, len as u64);
        let mut all = Vec::new();
        read().read_to_end(&mut all).unwrap();
        assert!(all == data, "{len}");
        let go = AtomicBool::new(false);
        assert_eq!(hash_from(read(), &go, |_| ()), hash_file(&plain_copy, &go, |_| ()));
        // 跨块的一段；超出末尾的报错
        let (from, to) = (len as u64 / 3, len as u64);
        assert!(read_at(read(), from, to).unwrap() == data[from as usize..]);
        assert!(read_at(read(), 0, to + 1).is_err());
        let mut r = read();
        assert_eq!(r.seek(SeekFrom::End(0)).unwrap(), len as u64);
    }

    // 改动过的、块对调的、少了一截的都读不出；换个账号也读不出
    let good = std::fs::read(&path).unwrap();
    let sealed = CHUNK as usize + 28;
    let mut flipped = good.clone();
    flipped[100] ^= 1;
    let swapped = [&good[..24], &good[24 + sealed..24 + 2 * sealed], &good[24..24 + sealed], &good[24 + 2 * sealed..]].concat();
    // 后面少了的：断在块中间，正好少一块、两块，只剩文件头，末块只剩一点
    let cut = |n: usize| good[..n].to_vec();
    let short = [cut(24 + sealed - 5), cut(24 + 2 * sealed), cut(24 + sealed), cut(24), cut(24 + 2 * sealed + 28), cut(10)];
    for broken in short.into_iter().chain([flipped, swapped, b"plain text file, not sealed".to_vec()]) {
        std::fs::write(&path, broken).unwrap();
        let r = Vault::open(&account).unwrap().read(&path).map(|mut r| r.read_to_end(&mut Vec::new()).is_err());
        assert_ne!(r.ok(), Some(false));
    }
    std::fs::write(&path, &good).unwrap();
    assert!(Vault::open(&accounts.join("17")).unwrap().read(&path).is_err());

    // 用户自己选的位置、名字碰巧一样的别处目录不加密
    for other in [accounts.join("9/a.png"), accounts.join("x/9/direct/a.png"), PathBuf::from("D:\\direct\\a.png"), PathBuf::from("a.png")] {
        assert!(Vault::in_accounts(&accounts, &other).unwrap().is_none(), "{other:?}");
    }
}

#[test]
fn received_images_and_sent_screenshots_stay_encrypted() {
    run(async {
        let ca = TestCa::new();
        let (a, b): (PeerRef, PeerRef) = (peer(9, "dv_a"), peer(17, "dv_b"));
        let (ida, idb) = (ca.identity("vault-a", &a, 1), ca.identity("vault-b", &b, 2));
        let (dir_a, dir_b) = (ida.dir().to_path_buf(), idb.dir().to_path_buf());
        let (pa, pb) = (Peer::start(ida).await, Peer::start(idb).await);
        for p in [&pa, &pb] {
            p.node.set_trust(vec![a.clone(), b.clone()], vec![]);
        }
        // b 粘贴的截图存在自己的收件目录里，a 来取，也存进 a 的收件目录
        let data = bytes(2 * CHUNK as usize + 500);
        let plain = temp_dir("vault-src").join("截图.png");
        std::fs::write(&plain, &data).unwrap();
        let (src, dst) = (inbox_file(&dir_b, "s.png").unwrap(), inbox_file(&dir_a, "r.png").unwrap());
        Vault::open(&dir_b).unwrap().put(&src, &data).unwrap();
        let file = pb.share("m1", &plain, &dst);
        pb.files.lock().unwrap().get_mut("m1").unwrap()["path"] = src.to_str().unwrap().into();
        let part = part_of(&file);
        let steps = std::sync::Mutex::new(Vec::new());
        let fetch = async |f| {
            steps.lock().unwrap().clear();
            pa.node.fetch(&pb.target(), f, |n| steps.lock().unwrap().push(n)).await
        };
        assert_eq!(fetch(&file).await, Ok(file.path.clone()));
        assert!(!leaks(&dst, &data) && !leaks(&src, &data) && !part.exists());
        assert!(zone(&dst).is_none(), "收件目录里的是密文，不用标");
        let vault = Vault::open(&dir_a).unwrap();
        let read = || read_at(vault.clone().read(&dst).unwrap(), 0, data.len() as u64).unwrap();
        assert!(read() == data);

        // 上次收到第二块中间断了：整块的留着，半块重新取
        let done = std::fs::read(&dst).unwrap();
        std::fs::remove_file(&dst).unwrap();
        std::fs::write(&part, &done[..24 + CHUNK as usize + 28 + 1000]).unwrap();
        fetch(&file).await.unwrap();
        assert_eq!(steps.lock().unwrap()[0], CHUNK);
        assert!(read() == data);
        // 没收完的部分解不开：从头取
        std::fs::remove_file(&dst).unwrap();
        let mut broken = done.clone();
        broken[60] ^= 1;
        std::fs::write(&part, broken).unwrap();
        fetch(&file).await.unwrap();
        assert!(read() == data);
        // 选好位置保存的照常是普通文件
        let mut open = file.clone();
        open.path = temp_dir("vault-dst").join("存到这.png").to_str().unwrap().into();
        let saved = fetch(&open).await.unwrap();
        assert!(std::fs::read(&saved).unwrap() == data);
        assert!(zone(Path::new(&saved)).unwrap().contains("ZoneId=3"), "和下载的一样标上“来自网络”");
    });
}

#[test]
fn discards_only_the_part_of_that_message() {
    let dir = temp_dir("discard");
    let path = dir.join("收.zip").to_str().unwrap().to_owned();
    let part = |id: &str| PathBuf::from(format!("{path}.{id}.part"));
    for p in [PathBuf::from(&path), part("m-1"), part("m-2")] {
        std::fs::write(p, b"x").unwrap();
    }
    assert_eq!(discard_part(&path, "m-1"), Ok(()));
    assert_eq!(discard_part(&path, "m-1"), Ok(()), "已经没有了也算删了");
    for id in ["", "..\\m-2", "m-2.part\0"] {
        assert!(discard_part(&path, id).is_err(), "{id:?}");
    }
    assert!(!part("m-1").exists() && part("m-2").exists() && Path::new(&path).exists());
}

fn id_at(ms: u64) -> String {
    let h = format!("{ms:012x}");
    format!("{}-{}-7abc-8def-0123456789ab", &h[..8], &h[8..])
}

#[test]
fn retention_goes_by_message_time() {
    let account = temp_dir("vault-prune");
    assert_eq!(prune_inbox(&account, u64::MAX), Ok(0), "还没有收件目录");
    let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap().as_millis() as u64;
    let day = 86_400_000;
    let put = |name: String, saved: u64| {
        let path = inbox_file(&account, &name).unwrap();
        let f = std::fs::File::create(&path).unwrap();
        f.set_modified(UNIX_EPOCH + Duration::from_millis(saved)).unwrap();
        path
    };
    // 十天前的消息今天才收到：按消息时间算，要删；没收完的部分也删
    let late = put(format!("{}.png", id_at(now - 10 * day)), now);
    let part = put(format!("{0}.png.{0}.part", id_at(now - 10 * day)), now);
    let new = put(format!("{}.png", id_at(now - day)), now);
    // 对方写的时间比收到的时间还晚、名字里没有时间的，按收到的时间
    let future = put(format!("{}.jpg", id_at(now + 900 * day)), now - 10 * day);
    let named = put("old.png".into(), now - 10 * day);
    let outside = account.join("p2p.key");
    std::fs::File::create(&outside).unwrap().set_modified(UNIX_EPOCH).unwrap();
    assert_eq!(prune_inbox(&account, now - 7 * day), Ok(4));
    for gone in [late, part, future, named] {
        assert!(!gone.exists(), "{gone:?}");
    }
    assert!(new.exists() && outside.exists());
}

#[test]
fn inbox_room_and_removal_stay_inside_the_inbox() {
    let account = temp_dir("vault-room");
    let room = inbox_room(&account).unwrap();
    assert!(room.used == 0 && room.free > 0, "还没有收件目录：{room:?}");
    let (a, b) = (inbox_file(&account, "a.png").unwrap(), inbox_file(&account, "b.png").unwrap());
    std::fs::write(&a, bytes(700)).unwrap();
    std::fs::write(&b, bytes(300)).unwrap();
    assert_eq!(inbox_room(&account).unwrap().used, 1000);

    assert_eq!(remove_received(&account, &a), Ok(true));
    assert_eq!(remove_received(&account, &a), Ok(true), "已经没有了也算删了");
    let mine = account.join("我的图.png");
    std::fs::write(&mine, b"x").unwrap();
    for other in [mine.clone(), account.join("direct/../我的图.png"), account.join("direct/.."), account.join("direct")] {
        assert_eq!(remove_received(&account, &other), Ok(false), "{other:?}");
    }
    assert!(mine.exists() && b.exists());
}

#[test]
fn a_new_database_key_drops_the_inbox() {
    let account = temp_dir("vault-key");
    drop(open_account_at(&account, 0).unwrap());
    let path = inbox_file(&account, "a.png").unwrap();
    Vault::open(&account).unwrap().put(&path, b"x").unwrap();
    drop(open_account_at(&account, 0).unwrap());
    assert!(path.exists());
    std::fs::write(account.join("local.key"), b"broken").unwrap();
    drop(open_account_at(&account, 0).unwrap());
    assert!(!path.exists(), "密钥换了，原来的读不出了");
}
