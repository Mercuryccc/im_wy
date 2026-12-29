//! 本地库读写的自动化验证（「本地加密库、登录态与本地搜索」）：用临时目录建库，
//! 覆盖合并写入、排序、序号与已读、联系人、地址表、保留期清理、检索文本、本地搜索、重开后的发送状态和时间解析。
//! 默认构建是普通 SQLite；`--all-features` 下同样的用例跑在 SQLCipher 上。

use im_desktop::plugins::localdb::{self as db, SearchQuery};
use rusqlite::Connection;
use serde_json::{json, Value};
use std::path::PathBuf;

const KEY: [u8; 32] = [7u8; 32];

fn temp_db(name: &str) -> PathBuf {
    let dir = std::env::temp_dir().join(format!("im-localdb-{}-{name}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    std::fs::create_dir_all(&dir).unwrap();
    dir.join("local.db")
}

fn open(name: &str) -> Connection {
    db::open(&temp_db(name), &KEY, 0).unwrap()
}

fn msg(conv: i64, id: &str, hlc: &str, created: Option<&str>, text: &str) -> Value {
    let mut m = json!({ "conv_id": conv, "id": id, "sender_kind": "user", "sender_id": 21, "kind": "text",
        "content": { "text": text }, "hlc": hlc, "origin": "online" });
    if let Some(c) = created {
        m["created_at"] = json!(c);
    }
    m
}

fn ids(list: &[Value]) -> Vec<&str> {
    list.iter().map(|m| m["id"].as_str().unwrap()).collect()
}

#[test]
fn conversations_merge_and_null_removes_field() {
    let conn = open("convs");
    db::put_conversation(&conn, &json!({ "id": 2, "type": "group", "name": "项目组", "max_seq": 3, "pinned": true })).unwrap();
    db::put_conversation(&conn, &json!({ "id": 2, "max_seq": 5, "pinned": null })).unwrap();
    db::put_conversation(&conn, &json!({ "id": 1, "type": "direct", "max_seq": 0 })).unwrap();
    let c = db::get_conversation(&conn, 2).unwrap().unwrap();
    assert_eq!(c, json!({ "id": 2, "type": "group", "name": "项目组", "max_seq": 5 }));
    assert_eq!(db::list_conversations(&conn).unwrap().len(), 2);
    db::remove_conversation(&conn, 2).unwrap();
    assert!(db::get_conversation(&conn, 2).unwrap().is_none());
    assert!(db::put_conversation(&conn, &json!({ "name": "没有 id" })).is_err());
}

#[test]
fn messages_sorted_by_hlc_then_id_and_recall_drops_content() {
    let conn = open("messages");
    db::put_message(&conn, &msg(1, "b", "300", None, "第三")).unwrap();
    db::put_message(&conn, &msg(1, "a", "300", None, "第二")).unwrap();
    db::put_message(&conn, &msg(1, "c", "100", None, "第一")).unwrap();
    db::put_message(&conn, &msg(2, "z", "1", None, "别的会话")).unwrap();
    assert_eq!(ids(&db::list_messages(&conn, 1).unwrap()), ["c", "a", "b"]);
    // 撤回：前端把 content: undefined 转成 null 传来，正文要真的删掉
    let recalled = json!({ "conv_id": 1, "id": "a", "content": null, "recalled": { "by": 21, "at": "2026-12-12T06:15:40Z" } });
    db::put_message(&conn, &recalled).unwrap();
    let a = db::get_message(&conn, 1, "a").unwrap().unwrap();
    assert!(a.get("content").is_none());
    assert_eq!(a["kind"], "text");
    assert!(db::put_message(&conn, &msg(1, "x", "12a", None, "hlc 不对")).is_err());
}

#[test]
fn seqs_and_reads_only_increase() {
    let conn = open("seqs");
    assert_eq!(db::get_local_max_seq(&conn, 1).unwrap(), None);
    db::set_local_max_seq(&conn, 1, 9).unwrap();
    db::set_local_max_seq(&conn, 1, 4).unwrap();
    assert_eq!(db::get_local_max_seq(&conn, 1).unwrap(), Some(9));
    assert_eq!(db::get_read_seq(&conn, 1).unwrap(), None);
    db::set_read_seq(&conn, 1, 6, Some(3)).unwrap();
    db::set_read_seq(&conn, 1, 2, None).unwrap();
    assert_eq!(db::get_read_seq(&conn, 1).unwrap(), Some(6));
    db::put_member_reads(&conn, 1, &[json!({ "user_id": 5, "read_seq": 8 }), json!({ "user_id": 3, "read_seq": 2 })]).unwrap();
    db::put_member_reads(&conn, 1, &[json!({ "user_id": 5, "read_seq": 4 })]).unwrap();
    assert_eq!(
        db::list_member_reads(&conn, 1).unwrap(),
        [json!({ "user_id": 3, "read_seq": 2 }), json!({ "user_id": 5, "read_seq": 8 })]
    );
}

#[test]
fn contacts_and_peers() {
    let conn = open("contacts");
    db::put_contacts(&conn, &[json!({ "id": 9, "display_name": "乙" }), json!({ "id": 4, "display_name": "甲" })]).unwrap();
    db::put_contacts(&conn, &[json!({ "id": 7 }), json!({ "id": 2 })]).unwrap();
    assert_eq!(db::list_contacts(&conn).unwrap(), [json!({ "id": 7 }), json!({ "id": 2 })]);
    let peer = |d: &str, port: i64| json!({ "user_id": 17, "device_id": d, "lan_addrs": ["10.0.0.2"], "p2p_port": port });
    db::replace_peers(&conn, &[peer("dv_a", 47100), peer("dv_b", 47100)]).unwrap();
    db::update_peers(&conn, &[peer("dv_b", 47101), peer("dv_c", 47100)], &[json!({ "user_id": 17, "device_id": "dv_a" })]).unwrap();
    assert_eq!(db::list_peers(&conn).unwrap(), [peer("dv_b", 47101), peer("dv_c", 47100)]);
    db::replace_peers(&conn, &[peer("dv_d", 1)]).unwrap();
    assert_eq!(db::list_peers(&conn).unwrap(), [peer("dv_d", 1)]);
}

#[test]
fn retention_prunes_only_older_server_messages() {
    let conn = open("retention");
    db::put_message(&conn, &msg(1, "old", "1", Some("2026-01-01T00:00:00Z"), "旧")).unwrap();
    db::put_message(&conn, &msg(1, "new", "2", Some("2026-06-01T08:00:00+08:00"), "新")).unwrap();
    db::put_message(&conn, &msg(1, "local", "3", None, "本机还没发出")).unwrap();
    assert_eq!(db::prune_messages_before(&conn, "not a time").unwrap(), 0);
    assert_eq!(db::prune_messages_before(&conn, "2026-03-01T00:00:00Z").unwrap(), 1);
    assert_eq!(ids(&db::list_messages(&conn, 1).unwrap()), ["new", "local"]);
}

fn search(conn: &Connection, q: &str, f: impl FnOnce(&mut SearchQuery)) -> Value {
    let mut query = SearchQuery { q: q.into(), ..Default::default() };
    f(&mut query);
    db::search_messages(conn, &query).unwrap()
}

fn hit_ids(res: &Value) -> Vec<&str> {
    res["items"].as_array().unwrap().iter().map(|h| h["message"]["id"].as_str().unwrap()).collect()
}

#[test]
fn local_search_matches_like_server_degraded_mode() {
    let conn = open("search");
    db::put_conversation(&conn, &json!({ "id": 1, "status": "active" })).unwrap();
    db::put_conversation(&conn, &json!({ "id": 2 })).unwrap();
    db::put_conversation(&conn, &json!({ "id": 3, "status": "left" })).unwrap();
    db::put_message(&conn, &msg(1, "m1", "10", Some("2026-12-01T00:00:00Z"), "明天评审 Review 三楼")).unwrap();
    db::put_message(&conn, &msg(1, "m2", "11", Some("2026-12-02T00:00:00Z"), "评审改到后天")).unwrap();
    let mut file = msg(2, "m3", "12", Some("2026-12-03T00:00:00Z"), "");
    file["kind"] = json!("file");
    file["content"] = json!({ "file": { "id": 8, "name": "评审纪要.docx" } });
    db::put_message(&conn, &file).unwrap();
    db::put_message(&conn, &msg(3, "m4", "13", Some("2026-12-04T00:00:00Z"), "已退出的群里的评审")).unwrap();
    let mut pending = msg(1, "m5", "14", None, "评审 发送中");
    pending["local"] = json!({ "status": "sending" });
    db::put_message(&conn, &pending).unwrap();
    let mut recalled = msg(1, "m6", "15", Some("2026-12-05T00:00:00Z"), "评审 已撤回");
    recalled["recalled"] = json!({ "by": 21, "at": "2026-12-05T00:01:00Z" });
    db::put_message(&conn, &recalled).unwrap();

    let all = search(&conn, " 评审 ", |_| {});
    assert_eq!(hit_ids(&all), ["m3", "m2", "m1"]);
    assert_eq!(all["total"], 3);
    assert_eq!(all["items"][0]["text"], "评审纪要.docx");
    assert_eq!(hit_ids(&search(&conn, "评审 review", |_| {})), ["m1"]);
    assert_eq!(hit_ids(&search(&conn, "评审", |q| q.conv_id = Some(1))), ["m2", "m1"]);
    assert_eq!(hit_ids(&search(&conn, "评审", |q| q.sender_id = Some(99))), Vec::<&str>::new());
    let ranged = search(&conn, "评审", |q| {
        q.from = Some("2026-12-02T00:00:00Z".into());
        q.to = Some("2026-12-03T00:00:00Z".into());
    });
    assert_eq!(hit_ids(&ranged), ["m2"]);
    let first = search(&conn, "评审", |q| q.limit = Some(2));
    assert_eq!((hit_ids(&first), first["next_offset"].clone()), (vec!["m3", "m2"], json!(2)));
    let second = search(&conn, "评审", |q| (q.limit, q.offset) = (Some(2), Some(2)));
    assert_eq!((hit_ids(&second), second.get("next_offset")), (vec!["m1"], None));
    assert_eq!(search(&conn, "  ", |_| {})["total"], 0);
    assert!(db::search_messages(&conn, &SearchQuery { q: "评审".into(), from: Some("昨天".into()), ..Default::default() }).is_err());
}

#[test]
fn reopen_keeps_data_and_fails_unsent() {
    let path = temp_db("reopen");
    {
        let conn = db::open(&path, &KEY, 0).unwrap();
        let mut sending = msg(1, "s", "5", None, "还没发出");
        sending["local"] = json!({ "status": "sending", "ask": { "model_id": "3:deepseek-chat" } });
        db::put_message(&conn, &sending).unwrap();
        let mut failed = msg(1, "f", "6", None, "早就失败");
        failed["local"] = json!({ "status": "failed", "error": "发送超时，请手动重发", "failedAt": 1 });
        db::put_message(&conn, &failed).unwrap();
        // 会话 1 的最后一条就是没发出的；会话 2 的 ID 一样，是别的消息
        db::put_conversation(&conn, &json!({ "id": 1, "name": "周会", "last_msg": sending })).unwrap();
        db::put_conversation(&conn, &json!({ "id": 2, "last_msg": { "id": "s", "content": { "text": "别的" } } })).unwrap();
        db::set_local_max_seq(&conn, 1, 3).unwrap();
    }
    let conn = db::open(&path, &KEY, 1234).unwrap();
    let s = db::get_message(&conn, 1, "s").unwrap().unwrap();
    assert_eq!(s["local"], json!({ "status": "failed", "failedAt": 1234, "ask": { "model_id": "3:deepseek-chat" } }));
    let convs = db::list_conversations(&conn).unwrap();
    let conv = |id: i64| convs.iter().find(|c| c["id"] == id).unwrap();
    assert_eq!((&conv(1)["last_msg"], &conv(1)["name"]), (&s, &json!("周会")));
    assert_eq!(conv(2)["last_msg"], json!({ "id": "s", "content": { "text": "别的" } }));
    let f = db::get_message(&conn, 1, "f").unwrap().unwrap();
    assert_eq!(f["local"]["error"], "发送超时，请手动重发");
    assert_eq!(db::get_local_max_seq(&conn, 1).unwrap(), Some(3));
    // 发送成功：local 去掉后有检索文本
    db::put_message(&conn, &json!({ "conv_id": 1, "id": "s", "local": null, "seq": 4, "created_at": "2026-12-01T00:00:00Z" })).unwrap();
    let s = db::get_message(&conn, 1, "s").unwrap().unwrap();
    assert_eq!(db::search_text(s.as_object().unwrap()), Some("还没发出".into()));
    db::put_conversation(&conn, &json!({ "id": 1 })).unwrap();
    assert_eq!(hit_ids(&search(&conn, "发出", |_| {})), ["s"]);
    db::clear(&conn).unwrap();
    assert!(db::list_messages(&conn, 1).unwrap().is_empty());
    assert_eq!(db::get_local_max_seq(&conn, 1).unwrap(), None);
}

#[test]
fn search_text_by_kind() {
    let text = |v: Value| db::search_text(v.as_object().unwrap());
    assert_eq!(text(json!({ "kind": "markdown", "content": { "title": "日报", "text": "**完成**" } })), Some("**完成**".into()));
    assert_eq!(text(json!({ "kind": "link", "content": { "title": "值班表", "url": "http://x" } })), Some("值班表".into()));
    let record = json!({ "kind": "chat_record", "content": { "title": "项目组的聊天记录", "items": [
        { "kind": "text", "content": { "text": "明天见" } }, { "kind": "file", "content": { "file": { "name": "a.txt" } } } ] } });
    assert_eq!(text(record), Some("项目组的聊天记录\n明天见".into()));
    assert_eq!(text(json!({ "kind": "image", "content": { "file": { "name": "截图.png" } } })), None);
    assert_eq!(text(json!({ "kind": "system", "content": { "event": "recall" } })), None);
    assert_eq!(text(json!({ "kind": "text", "content": { "text": "" } })), None);
}

#[test]
fn rfc3339_to_millis() {
    assert_eq!(db::parse_rfc3339_ms("1970-01-01T00:00:00Z"), Some(0));
    assert_eq!(db::parse_rfc3339_ms("2026-12-12T06:15:40.123Z"), Some(1_797_056_140_123));
    assert_eq!(db::parse_rfc3339_ms("2026-12-12T14:15:40.1+08:00"), Some(1_797_056_140_100));
    assert_eq!(db::parse_rfc3339_ms("2000-02-29T00:00:00.123456789-01:30"), Some(951_787_800_123));
    for bad in ["", "2026-12-12", "2026-12-12T06:15:40", "2026-13-01T00:00:00Z", "2026-12-12T06:15:40.Z", "２026-12-12T06:15:40Z"] {
        assert_eq!(db::parse_rfc3339_ms(bad), None, "{bad}");
    }
}

#[test]
fn pending_p2p_messages_and_meta() {
    let conn = open("p2p");
    for (conv, id, hlc, state) in [(2, "c", "30", "pending"), (1, "b", "20", "archived"), (1, "a", "10", "pending"), (1, "d", "40", "pending")] {
        let mut m = msg(conv, id, hlc, None, "直连");
        m["p2p"] = json!({ "state": state, "raw": "cmF3", "sig": "c2ln" });
        db::put_message(&conn, &m).unwrap();
    }
    db::put_message(&conn, &msg(1, "e", "50", None, "普通消息")).unwrap();
    assert_eq!(ids(&db::list_pending(&conn).unwrap()), ["a", "c", "d"]);
    // 用得上索引，消息多了也不用整表扫
    let plan: String = conn
        .query_row(
            "EXPLAIN QUERY PLAN SELECT data FROM messages WHERE json_extract(data, '$.p2p.state') = 'pending'",
            [],
            |r| r.get(3),
        )
        .unwrap();
    assert!(plan.contains("messages_p2p"), "{plan}");
    db::put_message(&conn, &json!({ "conv_id": 1, "id": "a", "hlc": "10", "p2p": { "state": "rejected" } })).unwrap();
    db::remove_message(&conn, 1, "d").unwrap();
    assert_eq!(ids(&db::list_pending(&conn).unwrap()), ["c"]);

    assert_eq!(db::get_meta(&conn, "crl").unwrap(), None);
    db::put_meta(&conn, "crl", Some(&json!({ "crl_number": 41 }))).unwrap();
    db::put_meta(&conn, "crl", Some(&json!({ "crl_number": 42 }))).unwrap();
    assert_eq!(db::get_meta(&conn, "crl").unwrap(), Some(json!({ "crl_number": 42 })));
    db::put_meta(&conn, "crl", None).unwrap();
    assert_eq!(db::get_meta(&conn, "crl").unwrap(), None);
}

// ---- 清理聊天记录缓存 ----

/// 会话 conv 里序号为 seq 的一条，extra 里的字段另外加上；seq 为 0 表示还没有序号。
fn put(conn: &Connection, conv: i64, seq: i64, id: &str, extra: Value) {
    let mut m = msg(conv, id, &(1000 + seq).to_string(), Some("2026-12-12T06:00:00Z"), id);
    if seq > 0 {
        m["seq"] = json!(seq);
    }
    for (k, v) in extra.as_object().unwrap() {
        m[k] = v.clone();
    }
    db::put_message(conn, &m).unwrap();
}

fn conv(conn: &Connection, id: i64, joined: i64) {
    db::put_conversation(conn, &json!({ "id": id, "type": "group", "max_seq": 9, "joined_seq": joined })).unwrap();
    db::set_local_max_seq(conn, id, 9).unwrap();
}

fn left(conn: &Connection, conv: i64) -> Vec<String> {
    db::list_messages(conn, conv).unwrap().iter().map(|m| m["id"].as_str().unwrap().to_string()).collect()
}

#[test]
fn clear_synced_drops_only_what_the_server_still_has() {
    let conn = open("clear-synced");
    conv(&conn, 1, 0);
    for seq in 7..=9 {
        put(&conn, 1, seq, &format!("s{seq}"), json!({}));
    }
    // 没有序号：排在后面的这几条一条都不能少
    put(&conn, 1, 0, "sending", json!({ "local": { "status": "sending" }, "hlc": "2001" }));
    put(&conn, 1, 0, "failed", json!({ "local": { "status": "failed" }, "hlc": "2002" }));
    put(&conn, 1, 0, "waiting", json!({ "p2p": { "state": "pending", "raw": "r", "sig": "s" }, "hlc": "2003" }));
    put(&conn, 1, 0, "refused", json!({ "p2p": { "state": "rejected", "reason": "bad_sig" }, "hlc": "2004" }));
    put(&conn, 1, 0, "unknown", json!({ "hlc": "2005" }));
    put(&conn, 1, 0, "archived", json!({ "p2p": { "state": "archived" }, "hlc": "2006" }));
    db::set_read_seq(&conn, 1, 8, Some(1)).unwrap();
    let before = db::list_messages(&conn, 1).unwrap();
    let usage = db::usage(&conn).unwrap();
    assert_eq!((&usage["waiting"], &usage["unsent"], &usage["refused"]), (&json!(1), &json!(2), &json!(1)));

    assert_eq!(db::clear_synced(&conn).unwrap(), 3, "只有三条带序号的");
    let after = db::list_messages(&conn, 1).unwrap();
    assert_eq!(ids(&after), ["sending", "failed", "waiting", "refused", "unknown", "archived"]);
    assert!(after.iter().all(|m| before.contains(m)), "留下的内容原样不动");
    assert_eq!(db::get_local_max_seq(&conn, 1).unwrap(), None, "下次从最近一页重新拉");
    assert_eq!(db::get_read_seq(&conn, 1).unwrap(), Some(8));
    assert!(db::get_conversation(&conn, 1).unwrap().is_some());
    assert_eq!(db::clear_synced(&conn).unwrap(), 0, "再清一次没有可删的");
}

#[test]
fn clear_synced_never_leaves_a_hole_in_the_middle() {
    let conn = open("clear-hole");
    // 5 号的文件只在本机有：它和比它新的留下，前面的删掉，本地最大序号不动
    conv(&conn, 1, 0);
    for seq in 3..=9 {
        let extra = if seq == 5 { json!({ "kind": "file", "origin": "p2p", "content": { "file": { "id": 0, "name": "图纸.pdf" } } }) } else { json!({}) };
        put(&conn, 1, seq, &format!("s{seq}"), extra);
    }
    // 重新进过群：4 号以前的服务端不再给看
    conv(&conn, 2, 4);
    for seq in 3..=6 {
        put(&conn, 2, seq, &format!("s{seq}"), json!({}));
    }
    // 文件已经在服务端的照删
    conv(&conn, 3, 4);
    put(&conn, 3, 5, "s5", json!({ "content": { "file": { "id": 88 } } }));
    // 会话对象不在本机：判断不了
    put(&conn, 4, 5, "s5", json!({}));
    db::set_local_max_seq(&conn, 4, 5).unwrap();

    assert_eq!(db::clear_synced(&conn).unwrap(), 3);
    assert_eq!(left(&conn, 1), ["s5", "s6", "s7", "s8", "s9"]);
    assert_eq!(left(&conn, 2), ["s3", "s4", "s5", "s6"]);
    assert_eq!(left(&conn, 3), Vec::<String>::new());
    assert_eq!(left(&conn, 4), ["s5"]);
    let max = |id| db::get_local_max_seq(&conn, id).unwrap();
    assert_eq!((max(1), max(2), max(3), max(4)), (Some(9), Some(9), None, Some(5)));
}

#[test]
fn clear_synced_keeps_what_was_archived_after_leaving() {
    let conn = open("clear-left");
    // 已经离开的群一条不清：以后又被拉回来时，以前的取不回来
    conv(&conn, 1, 0);
    db::put_conversation(&conn, &json!({ "id": 1, "status": "removed", "left_seq": 9 })).unwrap();
    // 离群后又被拉回来：离群以后才补传的，服务端存下了，序号在本人能看的范围之外，也取不回来；别的照清
    conv(&conn, 2, 5);
    db::put_conversation(&conn, &json!({ "id": 2, "status": "active" })).unwrap();
    for id in [1, 2] {
        put(&conn, id, 8, "s8", json!({}));
        put(&conn, id, 0, "late", json!({ "origin": "p2p", "p2p": { "state": "archived" } }));
    }
    assert_eq!(db::clear_synced(&conn).unwrap(), 1);
    assert_eq!((left(&conn, 1), left(&conn, 2)), (vec!["late".to_string(), "s8".to_string()], vec!["late".to_string()]));
    assert_eq!((db::get_local_max_seq(&conn, 1).unwrap(), db::get_local_max_seq(&conn, 2).unwrap()), (Some(9), None));
}

/// 删到符合 when 的那条就失败，像磁盘写满一样。
fn disk_full(conn: &Connection, when: &str) {
    let sql = format!("CREATE TEMP TRIGGER disk_full BEFORE DELETE ON messages WHEN {when} BEGIN SELECT RAISE(ABORT, 'disk full'); END;");
    conn.execute_batch(&sql).unwrap();
}

/// 一个会话清不掉时，前面的照样算数，后面的接着清。
#[test]
fn clear_synced_goes_on_after_a_conversation_fails() {
    let conn = open("clear-partly");
    for id in 1..=3 {
        conv(&conn, id, 0);
        put(&conn, id, 9, "s9", json!({}));
    }
    disk_full(&conn, "old.conv_id = 1");
    assert!(db::clear_synced(&conn).unwrap_err().contains("disk full"));
    assert_eq!((left(&conn, 1).len(), left(&conn, 2).len(), left(&conn, 3).len()), (1, 0, 0));
    let max = |id| db::get_local_max_seq(&conn, id).unwrap();
    assert_eq!((max(1), max(2), max(3)), (Some(9), None, None));
    conn.execute_batch("DROP TRIGGER temp.disk_full;").unwrap();
    assert_eq!(db::clear_synced(&conn).unwrap(), 1, "再清一次接着清");
}

/// 一个会话很大时分批删：写不下时删掉一部分，剩下的仍连到最新，再清一次接着清。
#[test]
fn clear_synced_deletes_a_big_conversation_in_batches() {
    let conn = open("clear-batches");
    conv(&conn, 1, 0);
    db::set_local_max_seq(&conn, 1, 5000).unwrap();
    conn.execute_batch("BEGIN").unwrap();
    for seq in (1..=5000).rev() {
        put(&conn, 1, seq, &format!("s{}", (seq * 7919) % 5003), json!({})); // id 的先后和序号无关
    }
    conn.execute_batch("COMMIT").unwrap();
    let seqs = || {
        let mut all: Vec<i64> = db::list_messages(&conn, 1).unwrap().iter().map(|m| m["seq"].as_i64().unwrap()).collect();
        all.sort_unstable();
        all
    };
    disk_full(&conn, "json_extract(old.data, '$.seq') = 2500");
    assert!(db::clear_synced(&conn).unwrap_err().contains("disk full"));
    assert_eq!(seqs(), (2001..=5000).collect::<Vec<_>>(), "第一批已经删掉，第二批整批退回");
    assert_eq!(db::get_local_max_seq(&conn, 1).unwrap(), Some(5000), "没删完不能从最近一页重新拉");
    conn.execute_batch("DROP TRIGGER temp.disk_full;").unwrap();
    assert_eq!(db::clear_synced(&conn).unwrap(), 3000);
    assert_eq!(db::get_local_max_seq(&conn, 1).unwrap(), None);
}

/// 最后一批和去掉最大序号一起提交：不会删空了还记着已经是最新的。
#[test]
fn clear_synced_forgets_the_max_seq_with_the_last_batch() {
    let conn = open("clear-last-batch");
    conv(&conn, 1, 0);
    put(&conn, 1, 9, "s9", json!({}));
    conn.execute_batch("CREATE TEMP TRIGGER stopped BEFORE UPDATE ON conv_state BEGIN SELECT RAISE(ABORT, 'stopped'); END;").unwrap();
    assert!(db::clear_synced(&conn).unwrap_err().contains("stopped"));
    assert_eq!((left(&conn, 1), db::get_local_max_seq(&conn, 1).unwrap()), (vec!["s9".to_string()], Some(9)));
    conn.execute_batch("DROP TRIGGER temp.stopped;").unwrap();
    // 本机已经没有消息、只剩序号的，也去掉
    conv(&conn, 2, 0);
    assert_eq!(db::clear_synced(&conn).unwrap(), 1);
    assert_eq!((db::get_local_max_seq(&conn, 1).unwrap(), db::get_local_max_seq(&conn, 2).unwrap()), (None, None));
}

/// 库缩不小（磁盘写满）时也把日志收掉，不占着剩下的地方。
#[test]
fn clear_synced_empties_the_log_even_when_it_cannot_shrink() {
    let path = temp_db("clear-log");
    let conn = db::open(&path, &KEY, 0).unwrap();
    conv(&conn, 1, 0);
    for seq in 1..=50 {
        put(&conn, 1, seq, &format!("s{seq}"), json!({ "content": { "text": "长".repeat(2000) } }));
    }
    // 附加的库到了上限，VACUUM 就做不成
    for i in 0..10 {
        conn.execute_batch(&format!("ATTACH ':memory:' AS extra{i}")).unwrap();
    }
    assert!(conn.execute_batch("VACUUM").is_err());
    let log = || std::fs::metadata(path.with_file_name("local.db-wal")).map_or(0, |m| m.len());
    assert!(log() > 0);
    assert_eq!(db::clear_synced(&conn).unwrap(), 50, "消息删掉了，不算失败");
    assert_eq!(log(), 0);
}

#[test]
fn clear_synced_gives_the_space_back() {
    let path = temp_db("clear-space");
    let conn = db::open(&path, &KEY, 0).unwrap();
    conv(&conn, 1, 0);
    let long = "长".repeat(2000);
    for seq in 1..=300 {
        put(&conn, 1, seq, &format!("s{seq}"), json!({ "content": { "text": long } }));
    }
    put(&conn, 1, 0, "waiting", json!({ "p2p": { "state": "pending" } }));
    let bytes = |c: &Connection| db::usage(c).unwrap()["bytes"].as_u64().unwrap();
    let disk = || ["local.db", "local.db-wal"].iter().map(|f| std::fs::metadata(path.with_file_name(f)).map_or(0, |m| m.len())).sum::<u64>();
    let was = bytes(&conn);
    assert!(was > 1_800_000 && disk() >= was);
    db::clear_synced(&conn).unwrap();
    assert!(bytes(&conn) < 200_000);
    assert_eq!(disk(), bytes(&conn), "文件真的变小了，日志也收掉了");
    drop(conn);
    // 压缩过的库重开还读得出，留下的还在
    let conn = db::open(&path, &KEY, 0).unwrap();
    assert_eq!(left(&conn, 1), ["waiting"]);
}
