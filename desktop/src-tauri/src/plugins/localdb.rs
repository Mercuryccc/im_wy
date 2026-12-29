//! 本地加密库的表结构和读写（「即时通讯 · 本地加密库、登录态与本地搜索」）。
//!
//! 一个账号一个库；库密钥（DPAPI）、按账号打开关闭、远程擦除和 Tauri 命令在 store.rs，这里只管打开后的连接：
//! 会话、消息、本地最大序号与已读位置、成员已读、联系人、地址表缓存、保留期清理和本地搜索。
//! 读写语义与 @im/core 的内存实现（store-adapter.ts）一致：会话和消息按顶层字段合并，值为 null 的字段删掉
//! （前端把 undefined 转成 null 传来，撤回时正文才会真的删掉）；消息按 (hlc, id) 排序；序号只增不减。
//!
//! 默认编译用普通 SQLite，`PRAGMA key` 被忽略；打开 sqlcipher 特性才是加密库。

use rusqlite::types::Value as SqlValue;
use rusqlite::{params, Connection, ErrorCode, OptionalExtension};
use serde::Deserialize;
use serde_json::{json, Map, Value};
use std::path::Path;

const SCHEMA_VERSION: i64 = 1;

/// 库读不出：密钥不对（密钥文件丢了、普通 SQLite 与 SQLCipher 构建互换）或文件损坏。store.rs 据此删库重建。
pub const UNREADABLE: &str = "本地库读不出：密钥不对或文件损坏";

const SCHEMA: &str = "
CREATE TABLE IF NOT EXISTS convs (id INTEGER PRIMARY KEY, active INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS conv_state (
  conv_id INTEGER PRIMARY KEY, local_max_seq INTEGER, read_seq INTEGER, unread INTEGER);
CREATE TABLE IF NOT EXISTS messages (
  conv_id INTEGER NOT NULL, id TEXT NOT NULL, hlc INTEGER NOT NULL, created_ms INTEGER, sender_id INTEGER,
  pending INTEGER NOT NULL, body TEXT, data TEXT NOT NULL, PRIMARY KEY (conv_id, id)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS messages_order ON messages (conv_id, hlc, id);
CREATE INDEX IF NOT EXISTS messages_created ON messages (created_ms);
CREATE TABLE IF NOT EXISTS member_reads (
  conv_id INTEGER NOT NULL, user_id INTEGER NOT NULL, read_seq INTEGER NOT NULL,
  PRIMARY KEY (conv_id, user_id)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS contacts (pos INTEGER PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS peers (device_id TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS messages_p2p ON messages (conv_id) WHERE json_extract(data, '$.p2p.state') = 'pending';
";

fn db_err(e: rusqlite::Error) -> String {
    format!("本地库读写失败：{e}")
}

fn parse(s: String) -> Result<Value, String> {
    serde_json::from_str(&s).map_err(|e| format!("本地库数据损坏：{e}"))
}

fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

/// 打开本地库：设密钥并读一次校验（SQLCipher 密钥不对在这里返回 UNREADABLE）、建表，
/// 再把上次退出前还在发送中的消息标成发送失败（发送队列在内存里，重启后不会自己接着发）。
pub fn open(path: &Path, key: &[u8], now_ms: i64) -> Result<Connection, String> {
    let conn = Connection::open(path).map_err(|e| format!("打开本地库失败：{e}"))?;
    conn.busy_timeout(std::time::Duration::from_secs(5)).map_err(db_err)?;
    conn.execute_batch(&format!("PRAGMA key = \"x'{}'\";", hex(key)))
        .map_err(|e| format!("设置库密钥失败：{e}"))?;
    match conn.execute_batch("SELECT count(*) FROM sqlite_master;") {
        Err(rusqlite::Error::SqliteFailure(f, _))
            if matches!(f.code, ErrorCode::NotADatabase | ErrorCode::DatabaseCorrupt) =>
        {
            return Err(UNREADABLE.into())
        }
        r => r.map_err(|e| format!("本地库校验失败：{e}"))?,
    }
    let version: i64 = conn
        .query_row("PRAGMA user_version", [], |r| r.get(0))
        .map_err(db_err)?;
    if version > SCHEMA_VERSION {
        return Err("本地库由更新版本的程序建立，这个版本读不了".into());
    }
    conn.execute_batch(SCHEMA).map_err(db_err)?;
    conn.execute_batch(&format!(
        "PRAGMA user_version = {SCHEMA_VERSION}; PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL;"
    ))
    .map_err(db_err)?;
    fail_unsent(&conn, now_ms)?;
    Ok(conn)
}

/// 顶层字段合并：patch 里为 null 的字段删掉，其余覆盖。
fn merge(prev: Option<&str>, patch: &Map<String, Value>) -> Map<String, Value> {
    let mut obj = match prev.map(serde_json::from_str::<Value>) {
        Some(Ok(Value::Object(m))) => m,
        _ => Map::new(),
    };
    for (k, v) in patch {
        if v.is_null() {
            obj.remove(k);
        } else {
            obj.insert(k.clone(), v.clone());
        }
    }
    obj
}

// ---- 会话 ----

pub fn put_conversation(conn: &Connection, conv: &Value) -> Result<(), String> {
    let patch = conv.as_object().ok_or("会话不是对象")?;
    let id = patch.get("id").and_then(Value::as_i64).ok_or("会话缺少 id")?;
    let prev: Option<String> = conn
        .query_row("SELECT data FROM convs WHERE id = ?1", [id], |r| r.get(0))
        .optional()
        .map_err(db_err)?;
    let obj = merge(prev.as_deref(), patch);
    // 本人已退出、被移出或群已解散的会话搜不到（search.md「搜索范围」）
    let active = matches!(obj.get("status").and_then(Value::as_str), None | Some("active"));
    conn.execute(
        "INSERT INTO convs (id, active, data) VALUES (?1, ?2, ?3)
         ON CONFLICT(id) DO UPDATE SET active = ?2, data = ?3",
        params![id, active, Value::Object(obj).to_string()],
    )
    .map_err(db_err)?;
    Ok(())
}

pub fn get_conversation(conn: &Connection, id: i64) -> Result<Option<Value>, String> {
    let data: Option<String> = conn
        .query_row("SELECT data FROM convs WHERE id = ?1", [id], |r| r.get(0))
        .optional()
        .map_err(db_err)?;
    data.map(parse).transpose()
}

pub fn list_conversations(conn: &Connection) -> Result<Vec<Value>, String> {
    list_data(conn, "SELECT data FROM convs ORDER BY id", [])
}

/// 只删会话对象，消息留着（同内存实现）。
pub fn remove_conversation(conn: &Connection, id: i64) -> Result<(), String> {
    conn.execute("DELETE FROM convs WHERE id = ?1", [id]).map_err(db_err)?;
    Ok(())
}

fn list_data<P: rusqlite::Params>(conn: &Connection, sql: &str, p: P) -> Result<Vec<Value>, String> {
    let mut stmt = conn.prepare_cached(sql).map_err(db_err)?;
    let rows = stmt.query_map(p, |r| r.get::<_, String>(0)).map_err(db_err)?;
    rows.map(|r| r.map_err(db_err).and_then(parse)).collect()
}

// ---- 消息 ----

pub fn put_message(conn: &Connection, msg: &Value) -> Result<(), String> {
    let patch = msg.as_object().ok_or("消息不是对象")?;
    let conv_id = patch.get("conv_id").and_then(Value::as_i64).ok_or("消息缺少 conv_id")?;
    let id = patch.get("id").and_then(Value::as_str).ok_or("消息缺少 id")?;
    let prev: Option<String> = conn
        .query_row(
            "SELECT data FROM messages WHERE conv_id = ?1 AND id = ?2",
            params![conv_id, id],
            |r| r.get(0),
        )
        .optional()
        .map_err(db_err)?;
    write_message(conn, conv_id, id, merge(prev.as_deref(), patch))
}

fn write_message(conn: &Connection, conv_id: i64, id: &str, obj: Map<String, Value>) -> Result<(), String> {
    let hlc = obj
        .get("hlc")
        .and_then(Value::as_str)
        .and_then(|s| s.parse::<i64>().ok())
        .ok_or("消息的 hlc 不是整数")?;
    let created_ms = obj.get("created_at").and_then(Value::as_str).and_then(parse_rfc3339_ms);
    let sender_id = obj.get("sender_id").and_then(Value::as_i64);
    let pending = obj.contains_key("local");
    let body = search_text(&obj);
    conn.execute(
        "INSERT INTO messages (conv_id, id, hlc, created_ms, sender_id, pending, body, data)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)
         ON CONFLICT(conv_id, id) DO UPDATE SET
           hlc = ?3, created_ms = ?4, sender_id = ?5, pending = ?6, body = ?7, data = ?8",
        params![conv_id, id, hlc, created_ms, sender_id, pending, body, Value::Object(obj).to_string()],
    )
    .map_err(db_err)?;
    Ok(())
}

/// 消息的检索文本（search.md「检索文本」）。已撤回、还没发出或发送失败的、没有文字的类型
/// （image、sticker、system）返回 None，搜不到。
pub fn search_text(msg: &Map<String, Value>) -> Option<String> {
    if msg.contains_key("local") || msg.contains_key("recalled") {
        return None;
    }
    let content = msg.get("content")?;
    let field = |v: &Value, k: &str| v.get(k).and_then(Value::as_str).map(str::to_owned);
    let text = match msg.get("kind")?.as_str()? {
        "text" | "markdown" => field(content, "text"),
        "file" => content.get("file").and_then(|f| field(f, "name")),
        "link" | "card" => field(content, "title"),
        "chat_record" => {
            let mut parts: Vec<String> = field(content, "title").into_iter().collect();
            let items = content.get("items").and_then(Value::as_array);
            for item in items.into_iter().flatten() {
                parts.extend(item.get("content").and_then(|c| field(c, "text")));
            }
            Some(parts.join("\n"))
        }
        _ => None,
    }?;
    (!text.is_empty()).then_some(text)
}

pub fn get_message(conn: &Connection, conv_id: i64, id: &str) -> Result<Option<Value>, String> {
    let data: Option<String> = conn
        .query_row(
            "SELECT data FROM messages WHERE conv_id = ?1 AND id = ?2",
            params![conv_id, id],
            |r| r.get(0),
        )
        .optional()
        .map_err(db_err)?;
    data.map(parse).transpose()
}

/// 一个会话的全部本地消息，按 (hlc, id) 排序。
pub fn list_messages(conn: &Connection, conv_id: i64) -> Result<Vec<Value>, String> {
    list_data(conn, "SELECT data FROM messages WHERE conv_id = ?1 ORDER BY hlc, id", [conv_id])
}

pub fn remove_message(conn: &Connection, conv_id: i64, id: &str) -> Result<(), String> {
    conn.execute("DELETE FROM messages WHERE conv_id = ?1 AND id = ?2", params![conv_id, id])
        .map_err(db_err)?;
    Ok(())
}

/// 全部还没补传的降级消息，按 (hlc, id) 排序。条件和 messages_p2p 索引的写法相同，才用得上索引。
pub fn list_pending(conn: &Connection) -> Result<Vec<Value>, String> {
    list_data(
        conn,
        "SELECT data FROM messages WHERE json_extract(data, '$.p2p.state') = 'pending' ORDER BY hlc, id",
        [],
    )
}

/// 保留期：删掉 created_at 早于截止时间的消息，返回删了几条。没有 created_at 的（本机还没发出的）不删；
/// 截止时间不是合法时间时什么也不做（同内存实现）。
pub fn prune_messages_before(conn: &Connection, cutoff: &str) -> Result<usize, String> {
    let Some(ms) = parse_rfc3339_ms(cutoff) else { return Ok(0) };
    conn.execute("DELETE FROM messages WHERE created_ms < ?1", [ms]).map_err(db_err)
}

/// 清理时必须留下的、带序号的消息：删了就再也没有了。依次是：没发出去的（得到序号后就去掉标记，这里只是防备）；
/// 还没补传、服务端拒绝存档的直连消息；服务端还缺文件的；重新进群之前那一段的（服务端不再给看，?2 是现在的 joined_seq）。
/// 没有序号的一律留下，不在这里判断：已存档的也不一定取得回来，离群以后才补传的，序号在本人能看的范围之外。
const MUST_KEEP: &str = "(pending = 1
  OR coalesce(json_extract(data, '$.p2p.state') IN ('pending', 'rejected'), 0)
  OR coalesce(json_extract(data, '$.content.file.id') = 0, 0)
  OR json_extract(data, '$.seq') <= ?2)";

/// 一页多少字节。加了密钥的库由 SQLCipher 回答，给的是文字；普通 SQLite 给数字。
fn page_size(conn: &Connection) -> Result<i64, String> {
    match conn.query_row("PRAGMA page_size", [], |r| r.get(0)).map_err(db_err)? {
        SqlValue::Integer(n) => Ok(n),
        SqlValue::Text(s) => s.parse().map_err(|_| format!("本地库的页大小不对：{s}")),
        other => Err(format!("本地库的页大小不对：{other:?}")),
    }
}

/// 设置页「本地数据」：本地库的大小（字节，含还没并进主文件的），和清理时会留下的几类各有几条。
pub fn usage(conn: &Connection) -> Result<Value, String> {
    let pages: i64 = conn.query_row("PRAGMA page_count", [], |r| r.get(0)).map_err(db_err)?;
    let bytes = pages * page_size(conn)?;
    // 要看完整张表，三类一次数完
    conn.query_row(
        "SELECT coalesce(sum(state = 'pending'), 0), coalesce(sum(pending), 0), coalesce(sum(state = 'rejected'), 0)
         FROM (SELECT pending, json_extract(data, '$.p2p.state') AS state FROM messages)",
        [],
        |r| {
            let (waiting, unsent, refused): (i64, i64, i64) = (r.get(0)?, r.get(1)?, r.get(2)?);
            Ok(json!({ "bytes": bytes, "waiting": waiting, "unsent": unsent, "refused": refused }))
        },
    )
    .map_err(db_err)
}

/// 清理聊天记录缓存：只删服务端还取得回来的，返回删了几条。会话、已读位置、联系人和地址表都不动。
/// 会话对象要刚对过账（SyncEngine.clearSynced）：重新进过群的，joined_seq 是旧的就会删掉取不回来的那一段。
///
/// 一个会话里带序号的消息要一直连着：往前翻是从本机最小的序号接着取的，中间缺一段就再也没有人去取。
/// 所以要留的消息带序号时，比它新的一起留下；都删掉了的会话去掉本地最大序号，下次从最近一页重新拉。
///
/// 已经离开的会话不清：以后又被拉回来时，服务端只给看重新加入以后的，以前的删了就取不回来。
///
/// 分批删，每批一个事务：删掉的页要先写进日志，加密库的日志和删掉的一样大，一次删完时磁盘快满就一条也清不掉。
/// 某个会话删到一半失败时，已经删掉的照样算数，接着清后面的，最后返回第一个错误。
pub fn clear_synced(conn: &Connection) -> Result<usize, String> {
    let convs: Vec<(i64, i64)> = {
        // 会话对象不在本机的（从列表移除过）不清：不知道服务端从哪里开始给看
        let mut stmt = conn
            .prepare("SELECT id, coalesce(json_extract(data, '$.joined_seq'), 0) FROM convs WHERE active = 1 ORDER BY id")
            .map_err(db_err)?;
        let rows = stmt.query_map([], |r| Ok((r.get(0)?, r.get(1)?))).map_err(db_err)?;
        rows.collect::<Result<_, _>>().map_err(db_err)?
    };
    let mut removed = 0;
    let mut result = Ok(());
    for (conv_id, joined) in convs {
        result = result.and(clear_conversation(conn, conv_id, joined, &mut removed));
    }
    // 把空出来的地方还给磁盘。磁盘快满时会做不成：消息已经删了，空的地方以后接着用，不算失败。
    // 两句分开：库缩不小时也要把日志收掉，不然它停在写满时的大小，反而占着剩下的地方
    for sql in ["VACUUM", "PRAGMA wal_checkpoint(TRUNCATE)"] {
        if let Err(e) = conn.execute_batch(sql) {
            eprintln!("本地库没有缩小：{e}");
        }
    }
    result.map(|_| removed)
}

/// 一批删多少条。
const CLEAR_BATCH: usize = 2000;

/// 从最早的往后删：中途停下时，剩下的仍然连到最新一条，中间不缺。
fn clear_conversation(conn: &Connection, conv_id: i64, joined: i64, removed: &mut usize) -> Result<(), String> {
    let floor: Option<i64> = conn
        .query_row(
            &format!("SELECT min(json_extract(data, '$.seq')) FROM messages WHERE conv_id = ?1 AND {MUST_KEEP}"),
            [conv_id, joined],
            |r| r.get(0),
        )
        .map_err(db_err)?;
    let gone: Vec<String> = {
        let mut stmt = conn
            .prepare("SELECT id FROM messages WHERE conv_id = ?1 AND json_extract(data, '$.seq') < ?2 ORDER BY json_extract(data, '$.seq')")
            .map_err(db_err)?;
        let rows = stmt.query_map([conv_id, floor.unwrap_or(i64::MAX)], |r| r.get(0)).map_err(db_err)?;
        rows.collect::<Result<_, _>>().map_err(db_err)?
    };
    // 全部删完才去掉最大序号：剩着一半时去掉的话，会从最近一页重新拉，和剩下的中间缺一段。
    // 和最后一批一起提交：删空了、序号还在时程序被杀的话，会当作已经是最新的，断网时什么都看不到
    let forget = |conn: &Connection| match floor {
        Some(_) => Ok(0),
        None => conn.execute("UPDATE conv_state SET local_max_seq = NULL WHERE conv_id = ?1", [conv_id]),
    };
    let mut batches = gone.chunks(CLEAR_BATCH).peekable();
    if batches.peek().is_none() {
        forget(conn).map_err(db_err)?;
    }
    while let Some(batch) = batches.next() {
        let tx = conn.unchecked_transaction().map_err(db_err)?;
        {
            let mut stmt = tx.prepare("DELETE FROM messages WHERE conv_id = ?1 AND id = ?2").map_err(db_err)?;
            for id in batch {
                stmt.execute(params![conv_id, id]).map_err(db_err)?;
            }
        }
        if batches.peek().is_none() {
            forget(&tx).map_err(db_err)?;
        }
        tx.commit().map_err(db_err)?;
        *removed += batch.len();
    }
    Ok(())
}

fn fail_unsent(conn: &Connection, now_ms: i64) -> Result<(), String> {
    let rows: Vec<(i64, String, String)> = {
        let mut stmt = conn
            .prepare("SELECT conv_id, id, data FROM messages WHERE pending = 1")
            .map_err(db_err)?;
        let rows = stmt
            .query_map([], |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)))
            .map_err(db_err)?;
        rows.collect::<Result<_, _>>().map_err(db_err)?
    };
    for (conv_id, id, data) in rows {
        let Ok(Value::Object(mut obj)) = serde_json::from_str::<Value>(&data) else { continue };
        let status = obj.get("local").and_then(|l| l.get("status")).and_then(Value::as_str);
        if status == Some("sending") {
            // 其余的留着：AI 对话里的提问重发时要用原来选的模型（ask）
            if let Some(Value::Object(local)) = obj.get_mut("local") {
                local.remove("error");
                local.insert("status".into(), json!("failed"));
                local.insert("failedAt".into(), json!(now_ms));
            }
            write_message(conn, conv_id, &id, obj)?;
            // 会话的最后一条就是它：会话列表按这一份显示，一起标
            conn.execute(
                "UPDATE convs SET data = json_set(json_remove(data, '$.last_msg.local.error'),
                   '$.last_msg.local.status', 'failed', '$.last_msg.local.failedAt', ?3)
                 WHERE id = ?1 AND json_extract(data, '$.last_msg.id') = ?2 AND json_type(data, '$.last_msg.local') = 'object'",
                params![conv_id, id, now_ms],
            )
            .map_err(db_err)?;
        }
    }
    Ok(())
}

// ---- 本地最大序号、已读 ----

fn state_column(conn: &Connection, column: &str, conv_id: i64) -> Result<Option<i64>, String> {
    let v: Option<Option<i64>> = conn
        .query_row(&format!("SELECT {column} FROM conv_state WHERE conv_id = ?1"), [conv_id], |r| r.get(0))
        .optional()
        .map_err(db_err)?;
    Ok(v.flatten())
}

pub fn get_local_max_seq(conn: &Connection, conv_id: i64) -> Result<Option<i64>, String> {
    state_column(conn, "local_max_seq", conv_id)
}

pub fn set_local_max_seq(conn: &Connection, conv_id: i64, seq: i64) -> Result<(), String> {
    conn.execute(
        "INSERT INTO conv_state (conv_id, local_max_seq) VALUES (?1, max(?2, 0))
         ON CONFLICT(conv_id) DO UPDATE SET local_max_seq = max(coalesce(local_max_seq, 0), ?2)",
        params![conv_id, seq],
    )
    .map_err(db_err)?;
    Ok(())
}

pub fn get_read_seq(conn: &Connection, conv_id: i64) -> Result<Option<i64>, String> {
    state_column(conn, "read_seq", conv_id)
}

/// 已读位置只增不减；unread 不给时沿用原来的。
pub fn set_read_seq(conn: &Connection, conv_id: i64, read_seq: i64, unread: Option<i64>) -> Result<(), String> {
    conn.execute(
        "INSERT INTO conv_state (conv_id, read_seq, unread) VALUES (?1, max(?2, 0), ?3)
         ON CONFLICT(conv_id) DO UPDATE SET
           read_seq = max(coalesce(read_seq, 0), ?2), unread = coalesce(?3, unread)",
        params![conv_id, read_seq, unread],
    )
    .map_err(db_err)?;
    Ok(())
}

/// 成员已读位置：每人只增不减。reads 的每项是 { user_id, read_seq }。
pub fn put_member_reads(conn: &Connection, conv_id: i64, reads: &[Value]) -> Result<(), String> {
    let tx = conn.unchecked_transaction().map_err(db_err)?;
    for r in reads {
        let user = r.get("user_id").and_then(Value::as_i64).ok_or("已读位置缺少 user_id")?;
        let seq = r.get("read_seq").and_then(Value::as_i64).ok_or("已读位置缺少 read_seq")?;
        tx.execute(
            "INSERT INTO member_reads (conv_id, user_id, read_seq) VALUES (?1, ?2, max(?3, 0))
             ON CONFLICT(conv_id, user_id) DO UPDATE SET read_seq = max(read_seq, ?3)",
            params![conv_id, user, seq],
        )
        .map_err(db_err)?;
    }
    tx.commit().map_err(db_err)
}

pub fn list_member_reads(conn: &Connection, conv_id: i64) -> Result<Vec<Value>, String> {
    let mut stmt = conn
        .prepare_cached("SELECT user_id, read_seq FROM member_reads WHERE conv_id = ?1 ORDER BY user_id")
        .map_err(db_err)?;
    let rows = stmt
        .query_map([conv_id], |r| {
            Ok(json!({ "user_id": r.get::<_, i64>(0)?, "read_seq": r.get::<_, i64>(1)? }))
        })
        .map_err(db_err)?;
    rows.collect::<Result<_, _>>().map_err(db_err)
}

// ---- 联系人、地址表 ----

/// 联系人整体替换，保留传入的顺序。
pub fn put_contacts(conn: &Connection, contacts: &[Value]) -> Result<(), String> {
    let tx = conn.unchecked_transaction().map_err(db_err)?;
    tx.execute("DELETE FROM contacts", []).map_err(db_err)?;
    for (pos, c) in contacts.iter().enumerate() {
        tx.execute("INSERT INTO contacts (pos, data) VALUES (?1, ?2)", params![pos as i64, c.to_string()])
            .map_err(db_err)?;
    }
    tx.commit().map_err(db_err)
}

pub fn list_contacts(conn: &Connection) -> Result<Vec<Value>, String> {
    list_data(conn, "SELECT data FROM contacts ORDER BY pos", [])
}

fn upsert_peers(tx: &Connection, peers: &[Value]) -> Result<(), String> {
    for p in peers {
        let device = p.get("device_id").and_then(Value::as_str).ok_or("地址表条目缺少 device_id")?;
        tx.execute(
            "INSERT INTO peers (device_id, data) VALUES (?1, ?2) ON CONFLICT(device_id) DO UPDATE SET data = ?2",
            params![device, p.to_string()],
        )
        .map_err(db_err)?;
    }
    Ok(())
}

/// 地址表全量：整体替换（offline.md「地址表」：收齐全部分帧后再替换）。
pub fn replace_peers(conn: &Connection, peers: &[Value]) -> Result<(), String> {
    let tx = conn.unchecked_transaction().map_err(db_err)?;
    tx.execute("DELETE FROM peers", []).map_err(db_err)?;
    upsert_peers(&tx, peers)?;
    tx.commit().map_err(db_err)
}

/// 地址表增量：新增或有变化的按 device_id 覆盖，removed 里的删掉。
pub fn update_peers(conn: &Connection, peers: &[Value], removed: &[Value]) -> Result<(), String> {
    let tx = conn.unchecked_transaction().map_err(db_err)?;
    upsert_peers(&tx, peers)?;
    for r in removed {
        if let Some(device) = r.get("device_id").and_then(Value::as_str) {
            tx.execute("DELETE FROM peers WHERE device_id = ?1", [device]).map_err(db_err)?;
        }
    }
    tx.commit().map_err(db_err)
}

pub fn list_peers(conn: &Connection) -> Result<Vec<Value>, String> {
    list_data(conn, "SELECT data FROM peers ORDER BY device_id", [])
}

// ---- 零散的缓存（降级用的吊销列表、群成员名单等） ----

pub fn get_meta(conn: &Connection, key: &str) -> Result<Option<Value>, String> {
    let data: Option<String> = conn
        .query_row("SELECT data FROM meta WHERE key = ?1", [key], |r| r.get(0))
        .optional()
        .map_err(db_err)?;
    data.map(parse).transpose()
}

/// 整个值覆盖；None 表示删掉。
pub fn put_meta(conn: &Connection, key: &str, value: Option<&Value>) -> Result<(), String> {
    match value {
        Some(v) => conn.execute(
            "INSERT INTO meta (key, data) VALUES (?1, ?2) ON CONFLICT(key) DO UPDATE SET data = ?2",
            params![key, v.to_string()],
        ),
        None => conn.execute("DELETE FROM meta WHERE key = ?1", [key]),
    }
    .map_err(db_err)?;
    Ok(())
}

/// 清空全部表（内存实现的 clear）；退出登录不调它，见 store.rs。
pub fn clear(conn: &Connection) -> Result<(), String> {
    conn.execute_batch(
        "BEGIN; DELETE FROM convs; DELETE FROM conv_state; DELETE FROM messages; DELETE FROM member_reads;
         DELETE FROM contacts; DELETE FROM peers; DELETE FROM meta; COMMIT;",
    )
    .map_err(db_err)
}

// ---- 本地搜索 ----

/// 本地搜索的条件：同 GET /api/v1/search/messages 的筛选（conv_id、sender_id 为 0 表示不限，时间是 RFC 3339），
/// 翻页用本地偏移。
#[derive(Debug, Default, Deserialize)]
pub struct SearchQuery {
    pub q: String,
    pub conv_id: Option<i64>,
    pub sender_id: Option<i64>,
    pub from: Option<String>,
    pub to: Option<String>,
    pub offset: Option<usize>,
    pub limit: Option<usize>,
}

fn time_bound(s: Option<&str>, name: &str) -> Result<Option<i64>, String> {
    s.map(|s| parse_rfc3339_ms(s).ok_or(format!("{name} 不是合法时间"))).transpose()
}

/// 在本地加密库里按关键词逐行匹配（技术设计「检索分工」）：检索文本里不区分大小写地包含每个用空格分开的词，
/// 同 search.md 降级时的规则。只搜本人还在的会话，按 created_at 倒序。
/// 返回 { items: [{ message, text }], total, next_offset? }，text 是检索文本，前端据此生成高亮片段。
pub fn search_messages(conn: &Connection, q: &SearchQuery) -> Result<Value, String> {
    let lowered = q.q.to_lowercase();
    let terms: Vec<&str> = lowered.split_whitespace().collect();
    if terms.is_empty() {
        return Ok(json!({ "items": [], "total": 0 }));
    }
    let from = time_bound(q.from.as_deref(), "from")?;
    let to = time_bound(q.to.as_deref(), "to")?;
    let offset = q.offset.unwrap_or(0);
    let limit = q.limit.unwrap_or(50).clamp(1, 100);
    let mut total = 0usize;
    let mut page: Vec<(i64, String, String)> = Vec::new();
    {
        let mut stmt = conn
            .prepare_cached(
                "SELECT m.conv_id, m.id, m.body FROM messages m JOIN convs c ON c.id = m.conv_id AND c.active = 1
                 WHERE m.body IS NOT NULL AND m.created_ms IS NOT NULL
                   AND (?1 IS NULL OR m.conv_id = ?1) AND (?2 IS NULL OR m.sender_id = ?2)
                   AND (?3 IS NULL OR m.created_ms >= ?3) AND (?4 IS NULL OR m.created_ms < ?4)
                 ORDER BY m.created_ms DESC, m.hlc DESC, m.id DESC",
            )
            .map_err(db_err)?;
        let conv = q.conv_id.filter(|&v| v != 0);
        let sender = q.sender_id.filter(|&v| v != 0);
        let mut rows = stmt.query(params![conv, sender, from, to]).map_err(db_err)?;
        while let Some(row) = rows.next().map_err(db_err)? {
            let body: String = row.get(2).map_err(db_err)?;
            let lower = body.to_lowercase();
            if !terms.iter().all(|t| lower.contains(t)) {
                continue;
            }
            if total >= offset && page.len() < limit {
                page.push((row.get(0).map_err(db_err)?, row.get(1).map_err(db_err)?, body));
            }
            total += 1;
        }
    }
    let next = offset + page.len();
    let mut items = Vec::with_capacity(page.len());
    for (conv_id, id, text) in page {
        items.push(json!({ "message": get_message(conn, conv_id, &id)?, "text": text }));
    }
    let mut out = json!({ "items": items, "total": total });
    if next < total {
        out["next_offset"] = json!(next);
    }
    Ok(out)
}

// ---- 时间 ----

/// RFC 3339 时间（如 2026-12-12T06:15:40.000Z，也接受 +08:00 这样的偏移）换成 Unix 毫秒；格式不对返回 None。
pub fn parse_rfc3339_ms(s: &str) -> Option<i64> {
    let b = s.as_bytes();
    let num = |at: usize, len: usize| -> Option<i64> {
        let part = s.get(at..at + len)?;
        if !part.bytes().all(|c| c.is_ascii_digit()) {
            return None;
        }
        part.parse().ok()
    };
    if b.len() < 20 || b[4] != b'-' || b[7] != b'-' || !matches!(b[10], b'T' | b't') || b[13] != b':' || b[16] != b':' {
        return None;
    }
    let (year, month, day) = (num(0, 4)?, num(5, 2)?, num(8, 2)?);
    let (hour, minute, second) = (num(11, 2)?, num(14, 2)?, num(17, 2)?);
    if !(1..=12).contains(&month) || !(1..=31).contains(&day) || hour > 23 || minute > 59 || second > 60 {
        return None;
    }
    let mut i = 19;
    let mut millis = 0;
    if b[i] == b'.' {
        let start = i + 1;
        i = start;
        while i < b.len() && b[i].is_ascii_digit() {
            i += 1;
        }
        let frac = &s[start..i];
        if frac.is_empty() {
            return None;
        }
        millis = format!("{frac:0<3}")[..3].parse().ok()?;
    }
    let offset_min = match *b.get(i)? {
        b'Z' | b'z' if i + 1 == b.len() => 0,
        sign @ (b'+' | b'-') if i + 6 == b.len() && b[i + 3] == b':' => {
            let v = num(i + 1, 2)? * 60 + num(i + 4, 2)?;
            if sign == b'-' { -v } else { v }
        }
        _ => return None,
    };
    let secs = days_from_civil(year, month, day) * 86_400 + hour * 3_600 + minute * 60 + second - offset_min * 60;
    Some(secs * 1_000 + millis)
}

/// 公历日期到 1970-01-01 的天数（Howard Hinnant 的 days_from_civil）。
fn days_from_civil(year: i64, month: i64, day: i64) -> i64 {
    let y = if month <= 2 { year - 1 } else { year };
    let era = y.div_euclid(400);
    let yoe = y - era * 400;
    let mp = (month + 9) % 12;
    let doy = (153 * mp + 2) / 5 + day - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    era * 146_097 + doe - 719_468
}
