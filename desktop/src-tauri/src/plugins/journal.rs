//! 上传记录：桌面端退出时没传完的文件，重启登录后按记录接着传（「截图、标注与桌面端文件集成」）。
//!
//! 记录由前端的上传引擎（@im/core 的 UploadRecord）生成，这里按原样保存，不解析字段，只认 taskId。
//! 每个账号（服务器 + 用户）一个 JSON 文件，放在应用数据目录的 uploads 下；文件名取账号的摘要，
//! 不把服务器地址写进文件名。记录里只有本机路径、文件名、大小、校验值和上传会话 ID，没有消息内容。
//! 待「本地加密库、登录态与本地搜索」合并后改存本地加密库（见合并请求的待确认）。

use std::path::{Path, PathBuf};
use std::sync::Mutex;

use serde_json::Value;
use sha2::{Digest, Sha256};
use tauri::{AppHandle, Manager};

/// 记录放在应用数据目录下的这个文件夹；远程擦除时整个删掉（store.rs）。
pub const UPLOADS_DIR: &str = "uploads";

/// 同一时刻只让一个命令读写记录文件。
#[derive(Default)]
pub struct JournalLock(Mutex<()>);

fn task_id(rec: &Value) -> Option<&str> {
    rec.get("taskId").and_then(Value::as_str)
}

/// 账号对应的记录文件。
pub fn journal_file(dir: &Path, account: &str) -> PathBuf {
    let digest = Sha256::digest(account.as_bytes());
    let name: String = digest[..8].iter().map(|b| format!("{b:02x}")).collect();
    dir.join(format!("{name}.json"))
}

/// 读出全部记录；文件不存在或已损坏都当作没有记录。
pub fn load(file: &Path) -> Vec<Value> {
    std::fs::read(file)
        .ok()
        .and_then(|raw| serde_json::from_slice::<Vec<Value>>(&raw).ok())
        .unwrap_or_default()
}

/// 先写临时文件再改名，写到一半退出不会留下坏文件；没有记录时删掉文件。
pub fn store(file: &Path, records: &[Value]) -> Result<(), String> {
    if records.is_empty() {
        return match std::fs::remove_file(file) {
            Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(format!("删除上传记录失败：{e}")),
            _ => Ok(()),
        };
    }
    if let Some(dir) = file.parent() {
        std::fs::create_dir_all(dir).map_err(|e| format!("创建数据目录失败：{e}"))?;
    }
    let raw = serde_json::to_vec(records).map_err(|e| e.to_string())?;
    let tmp = file.with_extension("json.tmp");
    std::fs::write(&tmp, raw).map_err(|e| format!("写上传记录失败：{e}"))?;
    std::fs::rename(&tmp, file).map_err(|e| format!("写上传记录失败：{e}"))
}

/// 加入或替换同一任务的记录。
pub fn upsert(records: &mut Vec<Value>, rec: Value) -> Result<(), String> {
    let id = task_id(&rec).ok_or("上传记录缺少 taskId")?.to_owned();
    match records.iter_mut().find(|r| task_id(r) == Some(id.as_str())) {
        Some(slot) => *slot = rec,
        None => records.push(rec),
    }
    Ok(())
}

pub fn remove(records: &mut Vec<Value>, id: &str) -> bool {
    let before = records.len();
    records.retain(|r| task_id(r) != Some(id));
    records.len() != before
}

fn dir_of(app: &AppHandle) -> Result<PathBuf, String> {
    Ok(app
        .path()
        .app_local_data_dir()
        .map_err(|e| format!("找不到应用数据目录：{e}"))?
        .join(UPLOADS_DIR))
}

#[tauri::command]
pub fn upload_journal_list(
    app: AppHandle,
    lock: tauri::State<'_, JournalLock>,
    account: String,
) -> Result<Vec<Value>, String> {
    let _guard = lock.0.lock().map_err(|e| e.to_string())?;
    Ok(load(&journal_file(&dir_of(&app)?, &account)))
}

#[tauri::command]
pub fn upload_journal_save(
    app: AppHandle,
    lock: tauri::State<'_, JournalLock>,
    account: String,
    record: Value,
) -> Result<(), String> {
    let _guard = lock.0.lock().map_err(|e| e.to_string())?;
    let file = journal_file(&dir_of(&app)?, &account);
    let mut records = load(&file);
    upsert(&mut records, record)?;
    store(&file, &records)
}

#[tauri::command]
pub fn upload_journal_remove(
    app: AppHandle,
    lock: tauri::State<'_, JournalLock>,
    account: String,
    task_id: String,
) -> Result<(), String> {
    let _guard = lock.0.lock().map_err(|e| e.to_string())?;
    let file = journal_file(&dir_of(&app)?, &account);
    let mut records = load(&file);
    if remove(&mut records, &task_id) {
        store(&file, &records)?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn temp_dir(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!("im-desktop-journal-{}-{name}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        dir
    }

    #[test]
    fn file_name_hides_account_and_differs_per_account() {
        let dir = temp_dir("name");
        let a = journal_file(&dir, "im.example:8443#7");
        let b = journal_file(&dir, "im.example:8443#8");
        assert_ne!(a, b);
        let name = a.file_name().unwrap().to_string_lossy().into_owned();
        assert!(!name.contains("example"));
        assert!(name.ends_with(".json"));
    }

    #[test]
    fn upsert_replaces_same_task_and_remove_deletes() {
        let mut list = Vec::new();
        upsert(&mut list, json!({"taskId": "t1", "uploadId": null})).unwrap();
        upsert(&mut list, json!({"taskId": "t2"})).unwrap();
        upsert(&mut list, json!({"taskId": "t1", "uploadId": "u9"})).unwrap();
        assert_eq!(list.len(), 2);
        assert_eq!(list[0]["uploadId"], "u9");
        assert!(upsert(&mut list, json!({"name": "缺任务号"})).is_err());
        assert!(remove(&mut list, "t1"));
        assert!(!remove(&mut list, "t1"));
        assert_eq!(list.len(), 1);
    }

    #[test]
    fn store_and_load_round_trip_then_empty_removes_file() {
        let dir = temp_dir("store");
        let file = journal_file(&dir, "a#1");
        assert!(load(&file).is_empty());
        let recs = vec![json!({"taskId": "t1", "path": "D:\\资料\\巡检.bin", "size": 5})];
        store(&file, &recs).unwrap();
        assert_eq!(load(&file), recs);
        store(&file, &[]).unwrap();
        assert!(!file.exists());
        // 损坏的文件当作没有记录
        std::fs::create_dir_all(&dir).unwrap();
        std::fs::write(&file, b"{not json").unwrap();
        assert!(load(&file).is_empty());
    }
}
