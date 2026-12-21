//! 本地加密库原型：SQLCipher 数据库 + DPAPI 保护的密钥文件。
//!
//! 验证项（「验证：Tauri 桌面能力」）：本地库文件不能用普通 SQLite 打开；密钥不落明文。
//! 结构：`app_data_dir()/local.key` 存 DPAPI 加密后的 32 字节库密钥；
//! `app_data_dir()/local.db` 是 SQLCipher 库，浏览器端不落盘（计划规定
//! 浏览器端消息只在内存），桌面端的会话、消息、联系人缓存都进这里。
//!
//! 默认编译用普通 SQLite（bundled），打开 `sqlcipher` 特性（--all-features）
//! 才是真正的 SQLCipher；加密行为验证与 CI 都用该特性。

use rusqlite::Connection;
use serde_json::Value;
use tauri::{AppHandle, Manager};

const KEY_FILE: &str = "local.key";
const DB_FILE: &str = "local.db";
const KEY_LEN: usize = 32;

// ---------- 密钥文件（DPAPI） ----------

#[cfg(windows)]
fn dpapi_protect(plain: &[u8]) -> Result<Vec<u8>, String> {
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
fn dpapi_unprotect(blob: &[u8]) -> Result<Vec<u8>, String> {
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

/// 读取或首次生成库密钥。密钥文件里是 DPAPI 密文，不是明文密钥。
#[cfg(windows)]
pub fn ensure_key_at(dir: &std::path::Path) -> Result<Vec<u8>, String> {
    std::fs::create_dir_all(dir).map_err(|e| format!("创建数据目录失败: {e}"))?;
    let path = dir.join(KEY_FILE);
    if path.exists() {
        let blob = std::fs::read(&path).map_err(|e| format!("读密钥文件失败: {e}"))?;
        let key = dpapi_unprotect(&blob)?;
        if key.len() != KEY_LEN {
            return Err("密钥文件解密后长度不对，数据目录可能被改动".into());
        }
        Ok(key)
    } else {
        let mut key = vec![0u8; KEY_LEN];
        getrandom::getrandom(&mut key).map_err(|e| format!("生成密钥失败: {e}"))?;
        std::fs::write(&path, dpapi_protect(&key)?)
            .map_err(|e| format!("写密钥文件失败: {e}"))?;
        Ok(key)
    }
}

#[cfg(not(windows))]
pub fn ensure_key_at(_dir: &std::path::Path) -> Result<Vec<u8>, String> {
    Err("DPAPI 只在 Windows 上实现".into())
}

// ---------- 本地库 ----------

fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

/// 打开本地库并校验密钥（执行一条查询强制验证，密钥错在这里报错）。
pub fn open_db_at(path: &std::path::Path, key: &[u8]) -> Result<Connection, String> {
    let conn = Connection::open(path).map_err(|e| format!("打开本地库失败: {e}"))?;
    // SQLCipher 十六进制密钥写法；普通 SQLite 下该 PRAGMA 被忽略
    conn.execute_batch(&format!("PRAGMA key = \"x'{}'\";", hex(key)))
        .map_err(|e| format!("设置库密钥失败: {e}"))?;
    // 强制读一次，密钥不对（SQLCipher）会报 "file is not a database"
    conn.execute_batch("SELECT count(*) FROM sqlite_master;")
        .map_err(|e| format!("本地库校验失败: {e}"))?;
    conn.execute_batch(
        "CREATE TABLE IF NOT EXISTS kv (
           k TEXT PRIMARY KEY,
           v TEXT NOT NULL,
           updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
         );",
    )
    .map_err(|e| format!("建表失败: {e}"))?;
    Ok(conn)
}

fn db_path(app: &AppHandle) -> Result<std::path::PathBuf, String> {
    let dir = app
        .path()
        .app_data_dir()
        .map_err(|e| format!("定位数据目录失败: {e}"))?;
    std::fs::create_dir_all(&dir).map_err(|e| format!("创建数据目录失败: {e}"))?;
    Ok(dir.join(DB_FILE))
}

/// 写入一个键值（原型用 kv 表；正式表结构在 im-core-sync 定）。
#[tauri::command]
pub fn local_db_set(app: AppHandle, k: String, v: Value) -> Result<(), String> {
    let key = ensure_key_at(
        db_path(&app)?
            .parent()
            .ok_or("数据目录路径异常")?,
    )?;
    let conn = open_db_at(&db_path(&app)?, &key)?;
    conn.execute(
        "INSERT INTO kv(k, v) VALUES(?1, ?2)
         ON CONFLICT(k) DO UPDATE SET v = ?2, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')",
        rusqlite::params![k, v.to_string()],
    )
    .map_err(|e| format!("写入本地库失败: {e}"))?;
    Ok(())
}

#[tauri::command]
pub fn local_db_get(app: AppHandle, k: String) -> Result<Option<Value>, String> {
    let key = ensure_key_at(
        db_path(&app)?
            .parent()
            .ok_or("数据目录路径异常")?,
    )?;
    let conn = open_db_at(&db_path(&app)?, &key)?;
    let found: Option<String> = conn
        .query_row("SELECT v FROM kv WHERE k = ?1", rusqlite::params![k], |r| {
            r.get(0)
        })
        .map(Some)
        .or_else(|e| match e {
            rusqlite::Error::QueryReturnedNoRows => Ok(None),
            other => Err(other),
        })
        .map_err(|e| format!("读取本地库失败: {e}"))?;
    found
        .map(|s| serde_json::from_str(&s).map_err(|e| format!("本地库数据损坏: {e}")))
        .transpose()
}
