//! 更新器原型：先验签名，再装更新。
//!
//! 验证项（「验证：Tauri 桌面能力」）：签名不对的更新包被拒绝。
//! 签名方案（原型）：Ed25519 对「更新包 SHA-256 摘要」的签名；
//! 大文件只读一遍算摘要，不把整个包读进内存。正式的密钥分发、
//! 与「imctl、离线包、备份恢复与升级」（ops-imctl，运维）的签名格式对齐、安装界面在「安装包、自动更新与下载页」（ops-installer）做（待确认）。

use base64::Engine as _;
use ed25519_dalek::{Signature, Verifier, VerifyingKey};

/// 内置公钥（原型占位值，正式公钥随安装包固定，ops-installer 定）。
/// 生成方式：`openssl genpkey -algorithm ed25519` 后取公钥 32 字节。
pub const UPDATE_PUBKEY: [u8; 32] = [
    // 占位：这 32 字节没有对应的私钥，任何签名对它都不成立，
    // 保证原型阶段不会误装未经验证的包。
    0x3b, 0x6a, 0x27, 0xbc, 0xce, 0xb6, 0xa4, 0xd7, 0x08, 0x5a, 0x64, 0x37, 0x62, 0x1f, 0xeb,
    0xd6, 0x8e, 0xd5, 0x73, 0x26, 0xe3, 0x9d, 0x6a, 0x7b, 0x8c, 0xc1, 0x11, 0x1f, 0x3e, 0x6f,
    0x93, 0x47,
];

/// 校验更新包：`package_sha256` 为包的 SHA-256 摘要（十六进制小写），
/// `sig_base64` 为对该摘要的 Ed25519 签名。通过返回 Ok，任何不符返回 Err。
pub fn verify_signature(
    package_sha256: &str,
    sig_base64: &str,
    pubkey: &VerifyingKey,
) -> Result<(), String> {
    let digest = sha256_hex_to_bytes(package_sha256)?;
    let sig = base64::engine::general_purpose::STANDARD
        .decode(sig_base64)
        .map_err(|_| "签名不是合法的 base64")?;
    let sig = Signature::from_slice(&sig).map_err(|_| "签名长度不对")?;
    pubkey
        .verify(&digest, &sig)
        .map_err(|_| "更新包签名校验失败，已拒绝安装")?;
    Ok(())
}

fn sha256_hex_to_bytes(hex_str: &str) -> Result<[u8; 32], String> {
    if hex_str.len() != 64 {
        return Err("SHA-256 摘要应为 64 个十六进制字符".into());
    }
    let mut out = [0u8; 32];
    for (i, chunk) in hex_str.as_bytes().chunks(2).enumerate() {
        let hi = (chunk[0] as char).to_digit(16).ok_or("摘要含非十六进制字符")?;
        let lo = (chunk[1] as char).to_digit(16).ok_or("摘要含非十六进制字符")?;
        out[i] = (hi * 16 + lo) as u8;
    }
    Ok(out)
}

/// 计算文件 SHA-256（分块读取，4 GB 文件内存占用恒定）。
pub fn file_sha256_hex(path: &std::path::Path) -> Result<String, String> {
    use sha2::{Digest, Sha256};
    let mut f = std::fs::File::open(path).map_err(|e| format!("打不开更新包: {e}"))?;
    let mut hasher = Sha256::new();
    let mut buf = vec![0u8; 1024 * 1024];
    loop {
        let n = std::io::Read::read(&mut f, &mut buf).map_err(|e| format!("读更新包失败: {e}"))?;
        if n == 0 {
            break;
        }
        hasher.update(&buf[..n]);
    }
    Ok(hasher
        .finalize()
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect())
}

/// 完整校验：对 `package_path` 的摘要验证 `sig_base64`。
#[tauri::command]
pub fn verify_update(
    package_path: String,
    sig_base64: String,
) -> Result<(), String> {
    let vk = VerifyingKey::from_bytes(&UPDATE_PUBKEY)
        .map_err(|_| "内置公钥非法")?;
    let path = std::path::PathBuf::from(package_path);
    let digest = file_sha256_hex(&path)?;
    verify_signature(&digest, &sig_base64, &vk)
}

/// 安装（原型占位）：校验通过后交给 ops-installer 的正式安装流程
/// （退出客户端 → msiexec 静默安装 → 重启；文案照原型
/// 「新版本 x.x.x 已下载 / 重启客户端后生效，聊天记录不受影响。/ 立即重启 / 稍后」）。
#[cfg(windows)]
pub fn install_msi_quiet(path: &std::path::Path) -> Result<(), String> {
    use std::os::windows::process::CommandExt;
    const CREATE_NO_WINDOW: u32 = 0x0800_0000;
    std::process::Command::new("msiexec")
        .args(["/i", &path.to_string_lossy(), "/qn", "/norestart"])
        .creation_flags(CREATE_NO_WINDOW)
        .status()
        .map(|_| ())
        .map_err(|e| format!("启动安装程序失败: {e}"))
}

#[cfg(not(windows))]
pub fn install_msi_quiet(_path: &std::path::Path) -> Result<(), String> {
    Err("安装流程只在 Windows 上实现".into())
}
