//! store 插件的自动化验证（「本地加密库、登录态与本地搜索」）：读写分派、远程擦除删哪些文件，
//! 以及（Windows）刷新令牌和设备 ID 不落明文、按账号建库、库或密钥读不出时删掉重建。

use im_desktop::plugins::{localdb, store};
use serde_json::{json, Value};
use std::path::PathBuf;

fn temp_dir(name: &str) -> PathBuf {
    let dir = std::env::temp_dir().join(format!("im-store-{}-{name}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    std::fs::create_dir_all(&dir).unwrap();
    dir
}

#[test]
fn call_dispatches_sync_store_ops() {
    let conn = localdb::open(&temp_dir("call").join("local.db"), &[1u8; 32], 0).unwrap();
    let call = |op: &str, args: Value| store::call(&conn, op, &args);
    call("putConversation", json!({ "conv": { "id": 3, "name": "项目组", "max_seq": 1 } })).unwrap();
    assert_eq!(call("getConversation", json!({ "id": 3 })).unwrap()["name"], "项目组");
    assert_eq!(call("getConversation", json!({ "id": 4 })).unwrap(), Value::Null);
    let msg = json!({ "conv_id": 3, "id": "m1", "kind": "text", "content": { "text": "周报" }, "hlc": "7",
        "created_at": "2026-12-01T00:00:00Z" });
    call("putMessage", json!({ "msg": msg })).unwrap();
    assert_eq!(call("listMessages", json!({ "convId": 3 })).unwrap(), json!([msg]));
    assert_eq!(call("getMessage", json!({ "convId": 3, "msgId": "m1" })).unwrap(), msg);
    call("setReadSeq", json!({ "convId": 3, "readSeq": 1 })).unwrap();
    assert_eq!(call("getReadSeq", json!({ "convId": 3 })).unwrap(), json!(1));
    assert_eq!(call("getLocalMaxSeq", json!({ "convId": 3 })).unwrap(), Value::Null);
    let found = call("searchMessages", json!({ "q": "周报", "conv_id": 0, "limit": 10 })).unwrap();
    assert_eq!(found["total"], 1);
    assert_eq!(call("pruneMessagesBefore", json!({ "cutoff": "2027-01-01T00:00:00Z" })).unwrap(), json!(1));
    call("putMeta", json!({ "key": "crl", "value": { "crl_number": 3 } })).unwrap();
    assert_eq!(call("getMeta", json!({ "key": "crl" })).unwrap(), json!({ "crl_number": 3 }));
    call("putMeta", json!({ "key": "crl", "value": null })).unwrap();
    assert_eq!(call("getMeta", json!({ "key": "crl" })).unwrap(), Value::Null);
    call("putMessage", json!({ "msg": { "conv_id": 3, "id": "m2", "hlc": "8", "p2p": { "state": "pending" } } })).unwrap();
    assert_eq!(call("listPending", json!({})).unwrap()[0]["id"], "m2");
    assert_eq!(call("usage", json!({})).unwrap()["waiting"], 1);
    assert_eq!(call("clearSynced", json!({})).unwrap(), json!(0));
    call("removeMessage", json!({ "convId": 3, "msgId": "m2" })).unwrap();
    assert_eq!(call("listPending", json!({})).unwrap(), json!([]));
    assert!(call("dropTable", json!({})).unwrap_err().contains("不认识"));
    assert!(call("getMessage", json!({ "convId": 3 })).unwrap_err().contains("msgId"));
    assert!(call("setLocalMaxSeq", json!({ "convId": 3, "seq": "9" })).unwrap_err().contains("不是整数"));
}

#[test]
fn wipe_removes_local_data_only() {
    let dir = temp_dir("wipe");
    std::fs::create_dir_all(dir.join("accounts/17")).unwrap();
    std::fs::write(dir.join("accounts/17/local.db"), b"db").unwrap();
    std::fs::write(dir.join("accounts/17/local.key"), b"key").unwrap();
    std::fs::create_dir_all(dir.join("uploads")).unwrap();
    std::fs::write(dir.join("uploads/a.json"), b"[]").unwrap();
    std::fs::write(dir.join("secrets.bin"), b"blob").unwrap();
    std::fs::create_dir_all(dir.join("EBWebView")).unwrap();
    // 断开直连、清浏览数据没成：本地数据照样删，令牌和设备 ID 留着，下次还能再删一次
    let failed = store::wipe_at(&dir, vec![Err("清除浏览数据失败".into()), Ok(())]).unwrap_err();
    assert!(failed.contains("清除浏览数据失败"), "{failed}");
    assert!(!dir.join("accounts").exists() && !dir.join("uploads").exists());
    assert!(dir.join("secrets.bin").exists(), "没删干净时不能丢掉设备 ID");
    store::wipe_at(&dir, vec![Ok(()), Ok(())]).unwrap();
    for gone in ["accounts", "uploads", "secrets.bin"] {
        assert!(!dir.join(gone).exists(), "{gone} 应被删掉");
    }
    assert!(dir.join("EBWebView").exists(), "WebView 的目录由 clear_all_browsing_data 处理，不直接删");
    store::wipe_at(&dir, vec![]).unwrap(); // 再擦一次也不报错
}

/// 一个文件被别的程序占着：其余账号的、同一目录里的照样删，设备 ID 留着；放开以后再擦就干净了。
#[cfg(windows)]
#[test]
fn wipe_continues_past_a_locked_file() {
    use std::os::windows::fs::OpenOptionsExt;
    let dir = temp_dir("wipe-locked");
    for account in ["17", "18", "19"] {
        std::fs::create_dir_all(dir.join("accounts").join(account).join("inbox")).unwrap();
        for file in ["local.db", "local.key", "inbox/a.docx"] {
            std::fs::write(dir.join("accounts").join(account).join(file), b"x").unwrap();
        }
    }
    std::fs::create_dir_all(dir.join("uploads")).unwrap();
    std::fs::write(dir.join("secrets.bin"), b"blob").unwrap();
    let locked = dir.join("accounts/17/inbox/a.docx");
    let held = std::fs::OpenOptions::new().read(true).share_mode(0).open(&locked).unwrap();
    let failed = store::wipe_at(&dir, vec![]).unwrap_err();
    assert!(failed.contains("a.docx"), "{failed}");
    for gone in ["accounts/17/local.db", "accounts/17/local.key", "accounts/18", "accounts/19", "uploads"] {
        assert!(!dir.join(gone).exists(), "{gone} 应被删掉");
    }
    assert!(locked.exists() && dir.join("secrets.bin").exists());
    drop(held);
    store::wipe_at(&dir, vec![]).unwrap();
    assert!(!dir.join("accounts").exists() && !dir.join("secrets.bin").exists());
}

#[cfg(windows)]
#[test]
fn secrets_are_not_plaintext() {
    let dir = temp_dir("secrets");
    let token = "rt_plain_token_value";
    store::secret_set_at(&dir, "im.refresh", json!({ "refresh_token": token, "device_id": "dv_1" })).unwrap();
    store::secret_set_at(&dir, "im.device_id", json!("dv_1")).unwrap();
    let bytes = std::fs::read(dir.join("secrets.bin")).unwrap();
    assert!(!bytes.windows(token.len()).any(|w| w == token.as_bytes()), "刷新令牌落了明文");
    assert_eq!(store::secret_get_at(&dir, "im.refresh").unwrap()["refresh_token"], token);
    // 退出登录：删掉刷新令牌，设备 ID 还在
    store::secret_set_at(&dir, "im.refresh", Value::Null).unwrap();
    assert_eq!(store::secret_get_at(&dir, "im.refresh"), None);
    assert_eq!(store::secret_get_at(&dir, "im.device_id"), Some(json!("dv_1")));
    store::secret_set_at(&dir, "im.device_id", Value::Null).unwrap();
    assert!(!dir.join("secrets.bin").exists(), "空了就删文件");
    // 文件坏了当作空的，还能接着写
    std::fs::write(dir.join("secrets.bin"), b"broken").unwrap();
    assert_eq!(store::secret_get_at(&dir, "im.device_id"), None);
    store::secret_set_at(&dir, "im.device_id", json!("dv_2")).unwrap();
    assert_eq!(store::secret_get_at(&dir, "im.device_id"), Some(json!("dv_2")));
}

#[cfg(windows)]
#[test]
fn account_db_is_rebuilt_when_unreadable() {
    let dir = temp_dir("account").join("accounts").join("17");
    let conv = json!({ "id": 1, "max_seq": 0 });
    {
        let conn = store::open_account_at(&dir, 0).unwrap();
        localdb::put_conversation(&conn, &conv).unwrap();
    }
    assert!(dir.join("local.key").exists() && dir.join("local.db").exists());
    {
        let conn = store::open_account_at(&dir, 0).unwrap();
        assert_eq!(localdb::get_conversation(&conn, 1).unwrap(), Some(conv.clone()), "重开还在");
    }
    // 库文件坏了：删掉重建，是空库
    std::fs::write(dir.join("local.db"), vec![0x5au8; 4096]).unwrap();
    {
        let conn = store::open_account_at(&dir, 0).unwrap();
        assert!(localdb::list_conversations(&conn).unwrap().is_empty());
        localdb::put_conversation(&conn, &conv).unwrap();
    }
    // 密钥文件坏了（DPAPI 解不开）：库也一起重建
    let mut key = std::fs::read(dir.join("local.key")).unwrap();
    let last = key.len() - 8;
    key[last] ^= 1;
    std::fs::write(dir.join("local.key"), key).unwrap();
    let conn = store::open_account_at(&dir, 0).unwrap();
    assert!(localdb::list_conversations(&conn).unwrap().is_empty());
}
