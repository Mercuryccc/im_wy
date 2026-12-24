//! 设备密钥和证书。每个账号一份，都用 DPAPI 加密：
//! - `accounts/<user_id>/p2p.key`：ECDSA P-256 私钥，第一次申请证书时在本机生成，不离开本机；
//! - `accounts/<user_id>/p2p.cert`：设备证书、设备 CA、根 CA。退出登录时删掉，密钥留着。

use std::path::{Path, PathBuf};

use rustls::pki_types::{pem::PemObject, CertificateDer};
use serde::{Deserialize, Serialize};

use super::der::{self, CertInfo};
use super::keys::Keys;
use super::{tls, PeerRef};
use crate::plugins::store::{dpapi_protect, dpapi_unprotect, remove_file, write_atomic};

const KEY_FILE: &str = "p2p.key";
const CERT_FILE: &str = "p2p.cert";

/// 前端交来的证书，字段同 link.ts 的 InstallCert；原样保存。
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct InstallCert {
    pub cert: String,
    pub chain: Vec<String>,
    pub renew_after: String,
    pub root_pem: String,
    pub device_ca_pem: String,
}

/// 字段同 link.ts 的 DirectCert。
#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct DirectCert {
    pub user_id: i64,
    pub device_id: String,
    pub serial: String,
    pub not_before: String,
    pub not_after: String,
    pub renew_after: String,
}

/// 装好的证书，已经和密钥、账号、终端对上。
pub struct Installed {
    pub info: CertInfo,
    pub renew_after: String,
    /// 握手时出示：设备证书和设备 CA。
    pub chain: Vec<CertificateDer<'static>>,
    pub root: CertificateDer<'static>,
}

impl Installed {
    pub fn summary(&self) -> DirectCert {
        DirectCert {
            user_id: self.info.peer.user_id,
            device_id: self.info.peer.device_id.clone(),
            serial: self.info.serial.clone(),
            not_before: der::rfc3339(self.info.not_before),
            not_after: der::rfc3339(self.info.not_after),
            renew_after: self.renew_after.clone(),
        }
    }
}

/// 一个账号在本机的身份。
pub struct Identity {
    pub me: PeerRef,
    dir: PathBuf,
    keys: Option<Keys>,
    pub cert: Option<Installed>,
}

impl Identity {
    /// 载入密钥和证书。读不出、或不是这台终端的证书，都当作没有，由前端重新申请。
    pub fn open(dir: &Path, me: PeerRef) -> Identity {
        let read = |name: &str| std::fs::read(dir.join(name)).ok().and_then(|blob| dpapi_unprotect(&blob).ok());
        let keys = read(KEY_FILE).and_then(|plain| Keys::from_pkcs8(plain).ok());
        let mut id = Identity { me, dir: dir.to_path_buf(), keys, cert: None };
        id.cert = read(CERT_FILE)
            .and_then(|plain| serde_json::from_slice::<InstallCert>(&plain).ok())
            .and_then(|c| id.check(&c).inspect_err(|e| log::warn!("本机的设备证书不能用：{e}")).ok());
        id
    }

    pub fn dir(&self) -> &Path {
        &self.dir
    }

    pub fn keys(&self) -> Option<&Keys> {
        self.keys.as_ref()
    }

    /// 证书请求；还没有密钥时先生成。
    pub fn csr(&mut self) -> Result<String, String> {
        if self.keys.is_none() {
            let keys = Keys::generate()?;
            std::fs::create_dir_all(&self.dir).map_err(|e| format!("创建数据目录失败：{e}"))?;
            write_atomic(&self.dir.join(KEY_FILE), &dpapi_protect(keys.pkcs8())?)?;
            self.keys = Some(keys);
        }
        self.keys.as_ref().ok_or("没有设备密钥")?.csr()
    }

    pub fn install(&mut self, cert: &InstallCert) -> Result<DirectCert, String> {
        let installed = self.check(cert)?;
        let plain = serde_json::to_vec(cert).map_err(|e| e.to_string())?;
        write_atomic(&self.dir.join(CERT_FILE), &dpapi_protect(&plain)?)?;
        let summary = installed.summary();
        self.cert = Some(installed);
        Ok(summary)
    }

    /// 退出登录：删证书，密钥留着。
    pub fn forget(&mut self) -> Result<(), String> {
        self.cert = None;
        remove_file(&self.dir.join(CERT_FILE))
    }

    fn check(&self, c: &InstallCert) -> Result<Installed, String> {
        let parse = |pem: &String| CertificateDer::from_pem_slice(pem.as_bytes()).map_err(|e| format!("证书读不出：{e:?}"));
        let cert = parse(&c.cert)?;
        let info = der::cert_info(&cert).ok_or("设备证书的内容不对")?;
        if info.peer != self.me {
            return Err("设备证书不是这台终端的".into());
        }
        if self.keys.as_ref().is_none_or(|k| k.public_key() != info.public_key) {
            return Err("设备证书和本机的密钥对不上".into());
        }
        let mut chain = vec![cert];
        for pem in &c.chain {
            chain.push(parse(pem)?);
        }
        let device_ca = parse(&c.device_ca_pem)?;
        if !chain.contains(&device_ca) {
            chain.push(device_ca);
        }
        let root = parse(&c.root_pem)?;
        tls::Chain::new(&root)?.check(&chain[0], &chain[1..], super::now_secs()).map_err(|e| format!("设备证书通不过校验：{e}"))?;
        Ok(Installed { info, renew_after: c.renew_after.clone(), chain, root })
    }
}
