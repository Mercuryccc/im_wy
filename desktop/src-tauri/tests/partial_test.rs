//! 桌面端下载的临时文件：接着写、核对、改名。

use std::fs;
use std::path::PathBuf;

use im_desktop::plugins::partial::{discard, finish, open, part_path, split_head, target as on_disk, write};
use sha2::{Digest, Sha256};

fn sha(data: &[u8]) -> String {
    Sha256::digest(data).iter().map(|b| format!("{b:02x}")).collect()
}

/// 每个用例一个空文件夹，返回要保存的路径。
fn target(name: &str) -> PathBuf {
    let dir = std::env::temp_dir().join(format!("im-partial-{}-{name}", std::process::id()));
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir_all(&dir).unwrap();
    dir.join("机房改造方案.zip")
}

fn files(path: &std::path::Path) -> Vec<String> {
    let mut names: Vec<_> =
        fs::read_dir(path.parent().unwrap()).unwrap().map(|e| e.unwrap().file_name().to_string_lossy().into_owned()).collect();
    names.sort();
    names
}

#[test]
fn resumes_from_what_is_on_disk_and_renames_after_checking() {
    let path = target("resume");
    let (data, hash) = (b"0123456789", sha(b"0123456789"));
    fs::write(&path, "旧的同名文件").unwrap();
    assert_eq!(open(&path, &hash, 10).unwrap(), 0);
    write(&path, &hash, 0, &data[..4]).unwrap();
    // 重启以后：从写下的地方接着
    assert_eq!(open(&path, &hash, 10).unwrap(), 4);
    assert_eq!(fs::read_to_string(&path).unwrap(), "旧的同名文件", "没下完之前不动原来的文件");
    write(&path, &hash, 4, &data[4..]).unwrap();
    assert_eq!(finish(&path, &hash, 10, on_disk(&path).as_deref()).unwrap(), Some(path.clone()));
    assert_eq!(fs::read(&path).unwrap(), data);
    assert_eq!(files(&path), ["机房改造方案.zip"], "临时文件改了名，不留下");
    #[cfg(windows)]
    {
        let mut zone = path.clone().into_os_string();
        zone.push(":Zone.Identifier");
        assert!(fs::read_to_string(zone).unwrap().contains("ZoneId=3"), "带着来自网络的标记");
    }
}

#[test]
fn wrong_content_is_never_saved() {
    let path = target("wrong");
    let hash = sha(b"0123456789");
    // 大小对、内容不对；大小不对
    for bad in [&b"012345678x"[..], b"01234"] {
        open(&path, &hash, 10).unwrap();
        write(&path, &hash, 0, bad).unwrap();
        assert_eq!(finish(&path, &hash, 10, None).unwrap(), None);
        assert!(files(&path).is_empty(), "坏的临时文件删掉，下次从头下");
    }
}

/// 下到只差改名。
fn downloaded(path: &std::path::Path, data: &[u8]) -> String {
    let hash = sha(data);
    open(path, &hash, data.len() as u64).unwrap();
    write(path, &hash, 0, data).unwrap();
    hash
}

#[test]
fn a_file_that_appeared_meanwhile_is_kept() {
    // 选位置时没有文件，下载途中用户自己存了一份
    let path = target("appeared");
    let chosen = on_disk(&path);
    let hash = downloaded(&path, b"0123456789");
    fs::write(&path, "用户刚存的").unwrap();
    let saved = finish(&path, &hash, 10, chosen.as_deref()).unwrap().unwrap();
    assert_eq!(saved, path.with_file_name("机房改造方案 (2).zip"));
    assert_eq!((fs::read_to_string(&path).unwrap(), fs::read(&saved).unwrap()), ("用户刚存的".into(), b"0123456789".to_vec()));

    // 选位置时同意换掉旧的，途中又改过；再下一次，(2) 已经有了
    let chosen = on_disk(&path);
    let hash = downloaded(&path, b"abc");
    fs::write(&path, "用户改过的内容").unwrap();
    assert_eq!(finish(&path, &hash, 3, chosen.as_deref()).unwrap(), Some(path.with_file_name("机房改造方案 (3).zip")));
    assert_eq!(fs::read_to_string(&path).unwrap(), "用户改过的内容");

    // 途中把一份更早的文件移过来：时间是旧的，也不是同意换掉的那一份
    let path = target("moved");
    let old = path.with_file_name("旧的.zip");
    fs::write(&old, "更早的文件").unwrap();
    std::thread::sleep(std::time::Duration::from_millis(50));
    let chosen = on_disk(&path);
    let hash = downloaded(&path, b"abc");
    fs::rename(&old, &path).unwrap();
    assert_ne!(finish(&path, &hash, 3, chosen.as_deref()).unwrap(), Some(path.clone()));
    assert_eq!(fs::read_to_string(&path).unwrap(), "更早的文件");
}

/// 核对时临时文件被别人拿走，不能把顺带建出来的空文件当成下好的。
#[test]
fn a_part_taken_away_while_checking_never_saves_an_empty_file() {
    let data = vec![7u8; 24 << 20];
    for round in 0..4 {
        let path = target(&format!("taken{round}"));
        let hash = downloaded(&path, &data);
        fs::write(&path, "原来的文件").unwrap();
        let chosen = on_disk(&path);
        let run = {
            let (path, hash, size) = (path.clone(), hash.clone(), data.len() as u64);
            std::thread::spawn(move || finish(&path, &hash, size, chosen.as_deref()))
        };
        std::thread::sleep(std::time::Duration::from_millis(5 + 10 * round));
        let _ = fs::remove_file(part_path(&path, &hash).unwrap());
        match run.join().unwrap() {
            Ok(saved) => assert_eq!(fs::metadata(saved.unwrap()).unwrap().len(), data.len() as u64, "说存好了就要是完整的"),
            Err(_) => assert_eq!(fs::read_to_string(&path).unwrap(), "原来的文件", "报错时不动原来的文件"),
        }
    }
}

#[test]
fn two_checks_of_one_part_leave_one_good_file() {
    let data = vec![9u8; 8 << 20];
    let path = target("twice");
    let hash = downloaded(&path, &data);
    let runs: Vec<_> = (0..2)
        .map(|_| {
            let (path, hash, size) = (path.clone(), hash.clone(), data.len() as u64);
            std::thread::spawn(move || finish(&path, &hash, size, None))
        })
        .collect();
    let saved: Vec<_> = runs.into_iter().filter_map(|r| r.join().unwrap().ok().flatten()).collect();
    assert_eq!(saved, std::slice::from_ref(&path));
    assert_eq!(files(&path), ["机房改造方案.zip"]);
    assert_eq!(fs::read(&path).unwrap(), data);
}

#[test]
fn write_at_an_older_offset_drops_what_follows() {
    let path = target("offset");
    let hash = sha(b"abcdXY");
    open(&path, &hash, 6).unwrap();
    write(&path, &hash, 0, b"abcdef").unwrap();
    write(&path, &hash, 4, b"XY").unwrap();
    assert!(finish(&path, &hash, 6, None).unwrap().is_some());
    // 中间不能空一段
    let path = target("gap");
    open(&path, &hash, 6).unwrap();
    assert!(write(&path, &hash, 3, b"def").unwrap_err().contains("被改动过"));
}

#[test]
fn part_file_belongs_to_one_content() {
    let path = target("content");
    let (a, b) = (sha(b"a"), sha(b"b"));
    open(&path, &a, 10).unwrap();
    write(&path, &a, 0, b"12345").unwrap();
    assert_eq!(open(&path, &b, 10).unwrap(), 0, "同一个位置、内容不同：不接着写");
    discard(&path, &b).unwrap();
    discard(&path, &b).unwrap(); // 已经没有了也不算错
    assert_eq!(open(&path, &a, 10).unwrap(), 5);
    assert_eq!(open(&path, &a, 4).unwrap(), 0, "比整个文件还大：清空重来");
}

#[test]
fn missing_folder_or_part_is_reported() {
    let path = target("missing");
    let hash = sha(b"x");
    assert!(write(&path, &hash, 0, b"x").unwrap_err().contains("不在了"));
    fs::remove_dir_all(path.parent().unwrap()).unwrap();
    assert!(open(&path, &hash, 1).unwrap_err().contains("不在了"));
}

#[test]
fn part_name_is_bounded_and_needs_a_real_hash() {
    let hash = sha(b"x");
    let part = part_path(&PathBuf::from(format!("C:\\d\\{}.zip", "长".repeat(250))), &hash).unwrap();
    assert!(part.file_name().unwrap().to_string_lossy().encode_utf16().count() < 255);
    let other = part_path(&PathBuf::from(format!("C:\\d\\{}二.zip", "长".repeat(249))), &hash).unwrap();
    assert_ne!(part, other, "前面一样的两个长名字各用各的临时文件");
    let short = part_path(&PathBuf::from("C:\\d\\a.zip"), &hash).unwrap();
    assert_eq!(short, PathBuf::from(format!("C:\\d\\a.zip.{}.part", &hash[..8])));
    for bad in ["", "..\\..\\evil", &hash.to_uppercase(), &hash[..63]] {
        assert!(part_path(&PathBuf::from("C:\\d\\a.zip"), bad).is_err());
    }
}

#[test]
fn write_request_is_length_prefixed_head_then_data() {
    let head = serde_json::json!({ "path": "C:\\资料\\a.zip", "sha256": "ab", "offset": 7 }).to_string();
    let mut body = (head.len() as u32).to_le_bytes().to_vec();
    body.extend(head.as_bytes());
    body.extend([0u8, 255, 1]);
    let (h, data) = split_head(&body).unwrap();
    assert_eq!((h.path, h.offset, data), (PathBuf::from("C:\\资料\\a.zip"), 7, &[0u8, 255, 1][..]));
    assert!(split_head(&body[..10]).is_none());
    assert!(split_head(&[1, 0]).is_none());
}
