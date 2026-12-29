//! 本地加密库与登录态（「即时通讯 · 本地加密库、登录态与本地搜索」）。
//!
//! 本机文件都在 `app_local_data_dir()`（不随漫游配置同步；DPAPI 密文本来也只有本机本用户解得开）：
//! - `secrets.bin`：DPAPI 加密的 JSON 对象，连接层 runtime.store 的键值（设备 ID、刷新令牌），刷新令牌不落明文；
//! - `accounts/<user_id>/local.key`：DPAPI 加密的 256 位库密钥，该账号首次登录时随机生成；
//! - `accounts/<user_id>/local.db`：SQLCipher 本地库，表结构和读写见 localdb.rs。每个账号一个库，换账号看不到别人的缓存；
//! - `uploads/`：上传记录（journal.rs）。
//!
//! 退出登录只关库；远程擦除先清 WebView 的浏览数据（缓存的图片、Cookie、localStorage），再删全部账号的本地库和密钥、
//! 上传记录，都删干净了最后删 secrets.bin。命令只接受主窗口调用，截图遮罩窗口碰不到本地库和令牌。
//!
//! 默认编译用普通 SQLite（开发和 clippy），打开 `sqlcipher` 特性（--all-features）才加密；
//! 正式构建（--release）不开这个特性编译不过，防止打出不加密的安装包。

#[cfg(all(not(debug_assertions), not(feature = "sqlcipher")))]
compile_error!("正式构建必须打开 sqlcipher 特性（--features sqlcipher），否则本地库不加密");

use std::path::{Path, PathBuf};
use std::sync::{Mutex, PoisonError};

use rusqlite::Connection;
use serde_json::{json, Map, Value};
use tauri::{AppHandle, Manager, State, Webview};

use super::localdb::{self, SearchQuery};
use super::p2p::commands::P2p;
use super::p2p::vault::{Vault, INBOX_DIR};

const KEY_FILE: &str = "local.key";
const DB_FILE: &str = "local.db";
const SECRETS_FILE: &str = "secrets.bin";
const ACCOUNTS_DIR: &str = "accounts";
const KEY_LEN: usize = 32;

struct OpenDb {
    user_id: i64,
    conn: Connection,
}

/// 当前打开的本地库（同一时刻只开一个账号的）和 secrets.bin 的读写锁。
#[derive(Default)]
pub struct LocalStore {
    db: Mutex<Option<OpenDb>>,
    secrets: Mutex<()>,
}

// ---------- 密钥文件（DPAPI） ----------

#[cfg(windows)]
pub(crate) fn dpapi_protect(plain: &[u8]) -> Result<Vec<u8>, String> {
    use windows::core::PCWSTR;
    use windows::Win32::Foundation::{HLOCAL, LocalFree};
    use windows::Win32::Security::Cryptography::{
        CryptProtectData, CRYPTPROTECT_UI_FORBIDDEN, CRYPT_INTEGER_BLOB,
    };
    unsafe {
        let input = CRYPT_INTEGER_BLOB {
            cbData: plain.len() as u32,
            pbData: plain.as_ptr() as *mut _,
        };
        let mut output = CRYPT_INTEGER_BLOB::default();
        CryptProtectData(
            &input,
            PCWSTR::null(),
            None,
            None,
            None,
            CRYPTPROTECT_UI_FORBIDDEN,
            &mut output,
        )
        .map_err(|e| format!("DPAPI 加密失败: {e}"))?;
        let out = std::slice::from_raw_parts(output.pbData, output.cbData as usize).to_vec();
        let _ = LocalFree(Some(HLOCAL(output.pbData as *mut _)));
        Ok(out)
    }
}

#[cfg(windows)]
pub(crate) fn dpapi_unprotect(blob: &[u8]) -> Result<Vec<u8>, String> {
    use windows::Win32::Foundation::{HLOCAL, LocalFree};
    use windows::Win32::Security::Cryptography::{
        CryptUnprotectData, CRYPTPROTECT_UI_FORBIDDEN, CRYPT_INTEGER_BLOB,
    };
    unsafe {
        let input = CRYPT_INTEGER_BLOB {
            cbData: blob.len() as u32,
            pbData: blob.as_ptr() as *mut _,
        };
        let mut output = CRYPT_INTEGER_BLOB::default();
        CryptUnprotectData(
            &input,
            None,
            None,
            None,
            None,
            CRYPTPROTECT_UI_FORBIDDEN,
            &mut output,
        )
        .map_err(|e| format!("DPAPI 解密失败（密钥文件损坏或换用户）: {e}"))?;
        let out = std::slice::from_raw_parts(output.pbData, output.cbData as usize).to_vec();
        let _ = LocalFree(Some(HLOCAL(output.pbData as *mut _)));
        Ok(out)
    }
}

#[cfg(not(windows))]
pub(crate) fn dpapi_protect(_plain: &[u8]) -> Result<Vec<u8>, String> {
    Err("DPAPI 只在 Windows 上实现".into())
}

#[cfg(not(windows))]
pub(crate) fn dpapi_unprotect(_blob: &[u8]) -> Result<Vec<u8>, String> {
    Err("DPAPI 只在 Windows 上实现".into())
}

/// 先写临时文件再改名，断电不留半个文件。
pub(crate) fn write_atomic(path: &Path, bytes: &[u8]) -> Result<(), String> {
    let tmp = path.with_extension("tmp");
    std::fs::write(&tmp, bytes).map_err(|e| format!("写文件失败：{e}"))?;
    std::fs::rename(&tmp, path).map_err(|e| format!("写文件失败：{e}"))
}

pub(crate) fn remove_file(path: &Path) -> Result<(), String> {
    match std::fs::remove_file(path) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(format!("删除 {} 失败：{e}", path.display())),
        _ => Ok(()),
    }
}

/// 有文件被别的程序占着、删不掉时，其余的照样删完再报错。
fn remove_dir(path: &Path) -> Result<(), String> {
    let Err(first) = std::fs::remove_dir_all(path) else { return Ok(()) };
    if first.kind() == std::io::ErrorKind::NotFound {
        return Ok(());
    }
    let mut left = None;
    for entry in std::fs::read_dir(path).into_iter().flatten().flatten() {
        let gone = match entry.file_type() {
            Ok(t) if t.is_dir() => remove_dir(&entry.path()),
            _ => remove_file(&entry.path()),
        };
        left = left.or(gone.err());
    }
    match left {
        Some(e) => Err(e),
        None => std::fs::remove_dir_all(path).map_err(|e| format!("删除 {} 失败：{e}", path.display())),
    }
}

/// 读取或首次生成库密钥。密钥文件里是 DPAPI 密文，不是明文密钥；密文被改动或换了 Windows 用户时报错。
pub fn ensure_key_at(dir: &Path) -> Result<Vec<u8>, String> {
    std::fs::create_dir_all(dir).map_err(|e| format!("创建数据目录失败：{e}"))?;
    let path = dir.join(KEY_FILE);
    if path.exists() {
        let blob = std::fs::read(&path).map_err(|e| format!("读密钥文件失败：{e}"))?;
        let key = dpapi_unprotect(&blob)?;
        if key.len() != KEY_LEN {
            return Err("密钥文件解密后长度不对，数据目录可能被改动".into());
        }
        Ok(key)
    } else {
        let mut key = vec![0u8; KEY_LEN];
        getrandom::getrandom(&mut key).map_err(|e| format!("生成密钥失败：{e}"))?;
        write_atomic(&path, &dpapi_protect(&key)?)?;
        Ok(key)
    }
}

fn remove_db(dir: &Path) -> Result<(), String> {
    for name in [KEY_FILE, DB_FILE, "local.db-wal", "local.db-shm"] {
        remove_file(&dir.join(name))?;
    }
    // 用同一个密钥加密的，换了密钥就读不出了
    remove_dir(&dir.join(INBOX_DIR))
}

/// 打开某账号的本地库。密钥读不出或库读不出（密钥丢了、文件坏了）就删掉重建：
/// 本地库只是缓存，登录后从服务端重新同步。其他错误（比如磁盘满）照常报错，不删。
pub fn open_account_at(dir: &Path, now_ms: i64) -> Result<Connection, String> {
    let first = ensure_key_at(dir).map_err(|e| (e, true)).and_then(|key| {
        localdb::open(&dir.join(DB_FILE), &key, now_ms).map_err(|e| {
            let unreadable = e == localdb::UNREADABLE;
            (e, unreadable)
        })
    });
    match first {
        Ok(conn) => Ok(conn),
        Err((e, true)) => {
            log::warn!("本地库重建：{e}");
            remove_db(dir)?;
            let key = ensure_key_at(dir)?;
            localdb::open(&dir.join(DB_FILE), &key, now_ms)
        }
        Err((e, false)) => Err(e),
    }
}


// ---------- 秘密（DPAPI） ----------

/// 读 secrets.bin。读不出（文件坏了、换了 Windows 用户）当作空的：里面只有设备 ID 和刷新令牌，丢了重新登录即可。
fn load_secrets(path: &Path) -> Map<String, Value> {
    let Ok(blob) = std::fs::read(path) else { return Map::new() };
    match dpapi_unprotect(&blob).ok().and_then(|plain| serde_json::from_slice(&plain).ok()) {
        Some(Value::Object(map)) => map,
        _ => {
            log::warn!("secrets.bin 读不出，当作空的");
            Map::new()
        }
    }
}

pub fn secret_get_at(dir: &Path, key: &str) -> Option<Value> {
    load_secrets(&dir.join(SECRETS_FILE)).remove(key)
}

/// 写一个键；value 为 null 时删掉。全删光了就删文件。
pub fn secret_set_at(dir: &Path, key: &str, value: Value) -> Result<(), String> {
    let path = dir.join(SECRETS_FILE);
    let mut map = load_secrets(&path);
    if value.is_null() {
        map.remove(key);
    } else {
        map.insert(key.to_owned(), value);
    }
    if map.is_empty() {
        return remove_file(&path);
    }
    std::fs::create_dir_all(dir).map_err(|e| format!("创建数据目录失败：{e}"))?;
    write_atomic(&path, &dpapi_protect(Value::Object(map).to_string().as_bytes())?)
}

/// 远程擦除（admin.md「device_wipe」）：删全部账号的本地库和库密钥、令牌和设备 ID、上传记录。
/// 调用方先关库。others 是另外几步的结果（断开直连、清 WebView 的浏览数据）。
/// 一步没成，别的照样做；全都成了才删令牌和设备 ID，否则下次带不来设备 ID，不会再删一次。
pub fn wipe_at(dir: &Path, others: Vec<Result<(), String>>) -> Result<(), String> {
    let steps = [remove_dir(&dir.join(ACCOUNTS_DIR)), remove_dir(&dir.join(super::journal::UPLOADS_DIR))];
    let failed: Vec<String> = others.into_iter().chain(steps).filter_map(Result::err).collect();
    if !failed.is_empty() {
        return Err(failed.join("；"));
    }
    remove_file(&dir.join(SECRETS_FILE))
}

// ---------- 读写分派 ----------

/// local_db_call 的分派：op 是 @im/core SyncStore 的方法名，args 是参数对象（键名同前端）。
pub fn call(conn: &Connection, op: &str, args: &Value) -> Result<Value, String> {
    let arg = |k: &str| args.get(k).filter(|v| !v.is_null()).ok_or(format!("{op} 缺少参数 {k}"));
    let int = |k: &str| arg(k)?.as_i64().ok_or(format!("{op} 的参数 {k} 不是整数"));
    let text = |k: &str| arg(k)?.as_str().ok_or(format!("{op} 的参数 {k} 不是字符串"));
    let list = |k: &str| arg(k)?.as_array().map(Vec::as_slice).ok_or(format!("{op} 的参数 {k} 不是数组"));
    let done = |r: Result<(), String>| r.map(|_| Value::Null);
    let many = |r: Result<Vec<Value>, String>| r.map(Value::Array);
    match op {
        "putConversation" => done(localdb::put_conversation(conn, arg("conv")?)),
        "getConversation" => Ok(json!(localdb::get_conversation(conn, int("id")?)?)),
        "listConversations" => many(localdb::list_conversations(conn)),
        "removeConversation" => done(localdb::remove_conversation(conn, int("id")?)),
        "putMessage" => done(localdb::put_message(conn, arg("msg")?)),
        "getMessage" => Ok(json!(localdb::get_message(conn, int("convId")?, text("msgId")?)?)),
        "listMessages" => many(localdb::list_messages(conn, int("convId")?)),
        "removeMessage" => done(localdb::remove_message(conn, int("convId")?, text("msgId")?)),
        "listPending" => many(localdb::list_pending(conn)),
        "pruneMessagesBefore" => Ok(json!(localdb::prune_messages_before(conn, text("cutoff")?)?)),
        "usage" => localdb::usage(conn),
        "clearSynced" => Ok(json!(localdb::clear_synced(conn)?)),
        "getLocalMaxSeq" => Ok(json!(localdb::get_local_max_seq(conn, int("convId")?)?)),
        "setLocalMaxSeq" => done(localdb::set_local_max_seq(conn, int("convId")?, int("seq")?)),
        "getReadSeq" => Ok(json!(localdb::get_read_seq(conn, int("convId")?)?)),
        "setReadSeq" => {
            let unread = args.get("unread").and_then(Value::as_i64);
            done(localdb::set_read_seq(conn, int("convId")?, int("readSeq")?, unread))
        }
        "putMemberReads" => done(localdb::put_member_reads(conn, int("convId")?, list("reads")?)),
        "listMemberReads" => many(localdb::list_member_reads(conn, int("convId")?)),
        "putContacts" => done(localdb::put_contacts(conn, list("contacts")?)),
        "listContacts" => many(localdb::list_contacts(conn)),
        "replacePeers" => done(localdb::replace_peers(conn, list("peers")?)),
        "updatePeers" => done(localdb::update_peers(conn, list("peers")?, list("removed")?)),
        "listPeers" => many(localdb::list_peers(conn)),
        "getMeta" => Ok(json!(localdb::get_meta(conn, text("key")?)?)),
        "putMeta" => {
            done(localdb::put_meta(conn, text("key")?, args.get("value").filter(|v| !v.is_null())))
        }
        "clear" => done(localdb::clear(conn)),
        "searchMessages" => {
            let query: SearchQuery =
                serde_json::from_value(args.clone()).map_err(|e| format!("搜索条件不对：{e}"))?;
            localdb::search_messages(conn, &query)
        }
        _ => Err(format!("本地库不认识的操作：{op}")),
    }
}

// ---------- 命令 ----------
// 都是 async：在后台线程跑，本地搜索逐行匹配时不卡界面。

pub(crate) fn main_only(webview: &Webview) -> Result<(), String> {
    if webview.label() == "main" {
        Ok(())
    } else {
        Err("只有主窗口能做这个操作".into())
    }
}

fn data_dir(app: &AppHandle) -> Result<PathBuf, String> {
    app.path().app_local_data_dir().map_err(|e| format!("找不到应用数据目录：{e}"))
}

/// 一个账号在本机的目录。
pub(crate) fn account_dir(app: &AppHandle, user_id: i64) -> Result<PathBuf, String> {
    if user_id <= 0 {
        return Err("账号 ID 不对".into());
    }
    Ok(data_dir(app)?.join(ACCOUNTS_DIR).join(user_id.to_string()))
}

/// 本机路径在某个账号的直连收件目录里时，读的时候要解密。
pub(crate) fn vault_of(app: &AppHandle, path: &Path) -> Result<Option<Vault>, String> {
    Vault::in_accounts(&data_dir(app)?.join(ACCOUNTS_DIR), path)
}

fn now_ms() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |d| d.as_millis() as i64)
}

/// 登录后打开该账号的本地库（首次登录时生成密钥、建库）；已打开别的账号时先关掉。
#[tauri::command]
pub async fn local_db_open(
    app: AppHandle,
    webview: Webview,
    state: State<'_, LocalStore>,
    user_id: i64,
) -> Result<(), String> {
    main_only(&webview)?;
    let dir = account_dir(&app, user_id)?;
    let mut db = state.db.lock().map_err(|e| e.to_string())?;
    if db.as_ref().is_some_and(|d| d.user_id == user_id) {
        return Ok(());
    }
    *db = None;
    *db = Some(OpenDb { user_id, conn: open_account_at(&dir, now_ms())? });
    Ok(())
}

/// 退出登录：只关库，本地库和密钥都留着。
#[tauri::command]
pub async fn local_db_close(webview: Webview, state: State<'_, LocalStore>) -> Result<(), String> {
    main_only(&webview)?;
    *state.db.lock().map_err(|e| e.to_string())? = None;
    Ok(())
}

#[tauri::command]
pub async fn local_db_call(
    webview: Webview,
    state: State<'_, LocalStore>,
    op: String,
    args: Value,
) -> Result<Value, String> {
    main_only(&webview)?;
    let db = state.db.lock().map_err(|e| e.to_string())?;
    call(&db.as_ref().ok_or("本地库没有打开")?.conn, &op, &args)
}

/// 远程擦除：断开直连，关库，清 WebView 的浏览数据，删本地数据。
#[tauri::command]
pub async fn local_wipe(app: AppHandle, webview: Webview, state: State<'_, LocalStore>, p2p: State<'_, P2p>) -> Result<(), String> {
    main_only(&webview)?;
    let stopped = p2p.stop(false); // 证书和密钥随账号目录一起删
    *state.db.lock().unwrap_or_else(PoisonError::into_inner) = None;
    let browsing = webview.clear_all_browsing_data().map_err(|e| format!("清除浏览数据失败：{e}"));
    let _guard = state.secrets.lock().unwrap_or_else(PoisonError::into_inner);
    wipe_at(&data_dir(&app)?, vec![stopped, browsing])
}

#[tauri::command]
pub async fn secret_get(
    app: AppHandle,
    webview: Webview,
    state: State<'_, LocalStore>,
    key: String,
) -> Result<Option<Value>, String> {
    main_only(&webview)?;
    let _guard = state.secrets.lock().map_err(|e| e.to_string())?;
    Ok(secret_get_at(&data_dir(&app)?, &key))
}

#[tauri::command]
pub async fn secret_set(
    app: AppHandle,
    webview: Webview,
    state: State<'_, LocalStore>,
    key: String,
    value: Value,
) -> Result<(), String> {
    main_only(&webview)?;
    let _guard = state.secrets.lock().map_err(|e| e.to_string())?;
    secret_set_at(&data_dir(&app)?, &key, value)
}
