//! 桌面端下载的临时文件：接着写、核对、改名。

use std::fs;
use std::path::PathBuf;

use im_desktop::plugins::partial::{discard, finish, open, part_path, split_head, write};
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
    assert!(finish(&path, &hash, 10).unwrap());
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
        assert!(!finish(&path, &hash, 10).unwrap());
        assert!(files(&path).is_empty(), "坏的临时文件删掉，下次从头下");
    }
}

#[test]
fn write_at_an_older_offset_drops_what_follows() {
    let path = target("offset");
    let hash = sha(b"abcdXY");
    open(&path, &hash, 6).unwrap();
    write(&path, &hash, 0, b"abcdef").unwrap();
    write(&path, &hash, 4, b"XY").unwrap();
    assert!(finish(&path, &hash, 6).unwrap());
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
