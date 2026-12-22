//! 「验证：Tauri 桌面能力」插件原型的自动化验证。
//!
//! 覆盖：
//! - 更新器：合法签名通过；签名或包被篡改被拒绝（验收「签名不对的更新包被拒绝」）
//! - 本地库（开 sqlcipher 特性时）：加密头、无密钥和错密钥打不开、正文不落明文
//!   （验收「本地库文件不能用普通 SQLite 打开」）
//! - DPAPI（Windows）：往返一致、密文被改后解密失败
//! - 截图（Windows）：至少一块显示器、每块返回完整的 RGBA 像素
//!
//! SQLCipher 用例需要 `--all-features`（`make desktop-check`）。

use base64::Engine as _;
use ed25519_dalek::{Signer, SigningKey, VerifyingKey};
use sha2::Digest;
use im_desktop::plugins::{store, updater};
#[cfg(all(windows, feature = "sqlcipher"))]
use im_desktop::plugins::localdb;
use rand_core::OsRng;

/// 用临时目录跑一遍「建库 → 写 → 关闭 → 重开」（正式表结构，见 localdb.rs），返回库文件字节。
#[cfg(all(windows, feature = "sqlcipher"))]
fn db_roundtrip(dir: &std::path::Path, key: &[u8]) -> Result<Vec<u8>, String> {
    let db = dir.join("local.db");
    let msg = serde_json::json!({ "conv_id": 1, "id": "m1", "kind": "text", "content": { "text": "明文不能出现在库文件里" }, "hlc": "1" });
    {
        let conn = localdb::open(&db, key, 0)?;
        localdb::put_message(&conn, &msg)?;
    }
    let conn = localdb::open(&db, key, 0)?;
    assert_eq!(localdb::get_message(&conn, 1, "m1")?, Some(msg));
    drop(conn);
    std::fs::read(&db).map_err(|e| e.to_string())
}

fn temp_dir(name: &str) -> std::path::PathBuf {
    let d = std::env::temp_dir().join(format!(
        "im-desktop-test-{}-{}",
        std::process::id(),
        name
    ));
    let _ = std::fs::remove_dir_all(&d);
    std::fs::create_dir_all(&d).unwrap();
    d
}

#[test]
fn updater_accepts_valid_signature_and_rejects_tampered() {
    let signing = SigningKey::generate(&mut OsRng);
    let vk: VerifyingKey = signing.verifying_key();

    let package = b"im-workbench-1.0.4.msi package bytes for test";
    let digest_bytes = sha2::Sha256::digest(package);
    let digest_hex: String = digest_bytes.iter().map(|b| format!("{b:02x}")).collect();
    let sig = signing.sign(&digest_bytes);
    let sig_b64 = base64::engine::general_purpose::STANDARD.encode(sig.to_bytes());

    // 合法签名通过
    updater::verify_signature(&digest_hex, &sig_b64, &vk).expect("合法签名应通过");

    // 包被篡改 → 拒绝
    let mut tampered = digest_bytes;
    tampered[0] ^= 0xff;
    let tampered_hex: String = tampered.iter().map(|b| format!("{b:02x}")).collect();
    assert!(updater::verify_signature(&tampered_hex, &sig_b64, &vk).is_err());

    // 签名被篡改 → 拒绝
    let mut bad_sig = sig.to_bytes();
    bad_sig[10] ^= 0x01;
    let bad_b64 = base64::engine::general_purpose::STANDARD.encode(bad_sig);
    assert!(updater::verify_signature(&digest_hex, &bad_b64, &vk).is_err());

    // 摘要格式不对 → 拒绝
    assert!(updater::verify_signature("abc", &sig_b64, &vk).is_err());

    // 用内置占位公钥：不存在任何合法签名，必须拒绝
    let builtin =
        VerifyingKey::from_bytes(&updater::UPDATE_PUBKEY).expect("内置公钥应合法");
    assert!(updater::verify_signature(&digest_hex, &sig_b64, &builtin).is_err());
}

#[test]
fn updater_rejects_wrong_digest_format() {
    let signing = SigningKey::generate(&mut OsRng);
    assert!(updater::verify_signature(
        "zzzz",
        &base64::engine::general_purpose::STANDARD.encode([0u8; 64]),
        &signing.verifying_key()
    )
    .is_err());
}

#[test]
fn updater_hashes_big_file_streaming() {
    let dir = temp_dir("sha-streaming");
    let path = dir.join("pkg.bin");
    // 8 MB，超过任何单次读缓冲，验证分块读取结果和整体一致
    let block = vec![0xA5u8; 1024 * 1024];
    {
        use std::io::Write;
        let mut f = std::fs::File::create(&path).unwrap();
        for _ in 0..8 {
            f.write_all(&block).unwrap();
        }
    }
    let hex = updater::file_sha256_hex(&path).unwrap();
    let mut hasher = sha2::Sha256::new();
    hasher.update(block.repeat(8));
    let want: String = hasher
        .finalize()
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect();
    assert_eq!(hex, want);
}

#[cfg(windows)]
#[test]
fn dpapi_roundtrip_and_tamper_detection() {
    // 生成密钥 → 文件里必须是密文；再读 → 同一把密钥（DPAPI 往返）
    let dir = temp_dir("dpapi-keyfile");
    let k1 = store::ensure_key_at(&dir).unwrap();
    let file_bytes = std::fs::read(dir.join("local.key")).unwrap();
    assert_ne!(file_bytes, k1, "密钥文件不能是明文密钥");
    assert_eq!(k1.len(), 32);
    let k2 = store::ensure_key_at(&dir).unwrap();
    assert_eq!(k1, k2, "重开应得到同一把密钥");

    // 密文被改动 → 解密必须失败（DPAPI 自带完整性校验）
    let tampered_dir = temp_dir("dpapi-tampered");
    std::fs::create_dir_all(&tampered_dir).unwrap();
    // 改数据区尾部（DPAPI 的完整性 MAC 覆盖数据段；头部版本字段不受保护）
    let mut bad = file_bytes.clone();
    let last = bad.len() - 8;
    bad[last] ^= 0x01;
    std::fs::write(tampered_dir.join("local.key"), bad).unwrap();
    assert!(
        store::ensure_key_at(&tampered_dir).is_err(),
        "被篡改的密钥文件应被拒绝"
    );
}

#[cfg(all(windows, feature = "sqlcipher"))]
#[test]
fn sqlcipher_db_is_encrypted_and_locked() {
    let dir = temp_dir("sqlcipher");
    let key = vec![0x42u8; 32];
    let db_bytes = db_roundtrip(&dir, &key).expect("加密库读写应成功");

    // 1. 文件头不是明文 SQLite 头（普通 SQLite 文件以 "SQLite format 3\0" 开头）
    assert_ne!(
        &db_bytes[..16],
        b"SQLite format 3\0",
        "本地库文件仍是明文 SQLite"
    );

    // 2. 不给密钥打不开
    {
        let conn = rusqlite::Connection::open(dir.join("local.db")).unwrap();
        let r = conn.query_row("SELECT count(*) FROM messages", [], |r| r.get::<_, i64>(0));
        assert!(r.is_err(), "无密钥应读不出数据");
    }

    // 3. 给错密钥也打不开，并且报“读不出”（store 据此删库重建）
    {
        let wrong: Vec<u8> = key.iter().map(|b| b ^ 0xff).collect();
        assert_eq!(localdb::open(&dir.join("local.db"), &wrong, 0).err().as_deref(), Some(localdb::UNREADABLE));
    }

    // 4. 文件里找不到消息正文的明文
    let needle = "明文不能出现在库文件里".as_bytes();
    assert!(!db_bytes.windows(needle.len()).any(|w| w == needle), "库文件里有明文正文");
}

#[cfg(windows)]
#[test]
fn capture_returns_rgba_per_monitor() {
    let shots = im_desktop::plugins::capture::capture_all().expect("截屏应成功");
    assert!(!shots.is_empty(), "至少应有一块显示器");
    for s in &shots {
        assert!(s.width > 0 && s.height > 0);
        assert!(s.scale >= 1.0);
        assert_eq!(s.rgba.len(), (s.width * s.height * 4) as usize, "每块显示器的像素是 RGBA、物理像素");
        assert!(s.rgba.chunks_exact(4).all(|p| p[3] == 255), "不透明");
    }
    println!(
        "显示器: {:?}",
        shots
            .iter()
            .map(|s| format!("{}x{} @({},{}) 缩放 {}", s.width, s.height, s.x, s.y, s.scale))
            .collect::<Vec<_>>()
    );
}
