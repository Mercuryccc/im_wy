//! 直连测试共用：自己拼的测试 CA（根 CA → 设备 CA → 设备证书，格式同 offline.md「设备证书的内容」）和装好证书的身份。
#![allow(dead_code)] // 每个测试文件只用到其中一部分

pub mod peer;

use im_desktop::plugins::p2p::der::{self, bit_string, sequence, spki, tlv, ECDSA_SHA256};
use im_desktop::plugins::p2p::identity::{Identity, InstallCert, Installed};
use im_desktop::plugins::p2p::keys::Keys;
use im_desktop::plugins::p2p::{now_secs, PeerRef};
use rustls::pki_types::CertificateDer;
use std::path::PathBuf;

pub const DAY: i64 = 86_400;
const BASIC_CA: &[u8] = &[0x30, 0x0f, 0x06, 0x03, 0x55, 0x1d, 0x13, 0x01, 0x01, 0xff, 0x04, 0x05, 0x30, 0x03, 0x01, 0x01, 0xff];
const SERVER_AUTH: &[u8] = &[0x06, 0x08, 0x2b, 0x06, 0x01, 0x05, 0x05, 0x07, 0x03, 0x01];
const CLIENT_AUTH: &[u8] = &[0x06, 0x08, 0x2b, 0x06, 0x01, 0x05, 0x05, 0x07, 0x03, 0x02];

pub fn peer(user_id: i64, device_id: &str) -> PeerRef {
    PeerRef { user_id, device_id: device_id.into() }
}

pub fn temp_dir(name: &str) -> PathBuf {
    let dir = std::env::temp_dir().join(format!("im-p2p-{}-{name}", std::process::id()));
    let _ = std::fs::remove_dir_all(&dir);
    std::fs::create_dir_all(&dir).unwrap();
    dir
}

/// 一张要签的设备证书；各项都能改错，用来造不合格的证书。
#[derive(Clone)]
pub struct Leaf {
    pub serial: u8,
    pub uris: Vec<String>,
    pub not_before: i64,
    pub not_after: i64,
    pub server_auth: bool,
    pub client_auth: bool,
}

impl Leaf {
    pub fn of(p: &PeerRef, serial: u8) -> Leaf {
        let uris = vec![format!("urn:im:user:{}", p.user_id), format!("urn:im:device:{}", p.device_id)];
        Leaf { serial, uris, not_before: now_secs() - DAY, not_after: now_secs() + 6 * DAY, server_auth: true, client_auth: true }
    }
}

/// 序列号：`40 00 … serial`，十六进制 32 位。
pub fn serial_hex(serial: u8) -> String {
    format!("40{:028x}{serial:02x}", 0)
}

pub struct TestCa {
    root_key: Keys,
    ca_key: Keys,
    pub root: Vec<u8>,
    pub ca: Vec<u8>,
}

fn name(cn: &str) -> Vec<u8> {
    sequence(&[&tlv(0x31, &[&sequence(&[&[0x06, 0x03, 0x55, 0x04, 0x03], &tlv(0x0c, &[cn.as_bytes()])])])])
}

fn utc(secs: i64) -> Vec<u8> {
    let digits: String = der::rfc3339(secs).chars().filter(char::is_ascii_digit).collect();
    tlv(0x17, &[&digits.as_bytes()[2..], b"Z"])
}

#[allow(clippy::too_many_arguments)]
fn sign(issuer: &str, key: &Keys, subject: &str, point: &[u8], serial: u8, from: i64, to: i64, exts: &[&[u8]]) -> Vec<u8> {
    let alg = sequence(&[ECDSA_SHA256]);
    let mut number = [0u8; 16];
    (number[0], number[15]) = (0x40, serial);
    let tbs = sequence(&[
        &[0xa0, 0x03, 0x02, 0x01, 0x02],
        &tlv(0x02, &[&number]),
        &alg,
        &name(issuer),
        &sequence(&[&utc(from), &utc(to)]),
        &name(subject),
        &spki(point),
        &tlv(0xa3, &[&sequence(exts)]),
    ]);
    sequence(&[&tbs, &alg, &bit_string(&key.sign(&tbs).unwrap())])
}

impl TestCa {
    pub fn new() -> TestCa {
        let (root_key, ca_key) = (Keys::generate().unwrap(), Keys::generate().unwrap());
        let (from, to) = (now_secs() - 30 * DAY, now_secs() + 365 * DAY);
        let root = sign("Root", &root_key, "Root", root_key.public_key(), 1, from, to, &[BASIC_CA]);
        let ca = sign("Root", &root_key, "Device CA", ca_key.public_key(), 2, from, to, &[BASIC_CA]);
        TestCa { root_key, ca_key, root, ca }
    }

    pub fn issue(&self, point: &[u8], leaf: &Leaf) -> Vec<u8> {
        let mut usages: Vec<&[u8]> = Vec::new();
        if leaf.server_auth {
            usages.push(SERVER_AUTH);
        }
        if leaf.client_auth {
            usages.push(CLIENT_AUTH);
        }
        let uris: Vec<u8> = leaf.uris.iter().flat_map(|u| tlv(0x86, &[u.as_bytes()])).collect();
        let eku = sequence(&[&[0x06, 0x03, 0x55, 0x1d, 0x25], &tlv(0x04, &[&sequence(&usages)])]);
        let san = sequence(&[&[0x06, 0x03, 0x55, 0x1d, 0x11], &tlv(0x04, &[&sequence(&[&uris])])]);
        sign("Device CA", &self.ca_key, "device", point, leaf.serial, leaf.not_before, leaf.not_after, &[&eku, &san])
    }

    pub fn install_cert(&self, cert: &[u8]) -> InstallCert {
        let pem = |d: &[u8]| der::pem("CERTIFICATE", d);
        InstallCert {
            cert: pem(cert),
            chain: vec![pem(&self.ca)],
            renew_after: der::rfc3339(now_secs() + DAY),
            root_pem: pem(&self.root),
            device_ca_pem: pem(&self.ca),
        }
    }

    /// 走正常步骤：生成密钥、签发、安装。
    pub fn identity(&self, name: &str, me: &PeerRef, serial: u8) -> Identity {
        let mut id = Identity::open(&temp_dir(name), me.clone());
        id.csr().unwrap();
        let cert = self.issue(id.keys().unwrap().public_key(), &Leaf::of(me, serial));
        id.install(&self.install_cert(&cert)).unwrap();
        id
    }

    /// 不经过安装时的检查，直接出示一张不合格的证书。
    pub fn rogue(&self, name: &str, me: &PeerRef, leaf: &Leaf) -> Identity {
        let mut id = self.identity(name, me, leaf.serial);
        let cert = self.issue(id.keys().unwrap().public_key(), leaf);
        if let Some(Installed { chain, .. }) = id.cert.as_mut() {
            chain[0] = CertificateDer::from(cert);
        }
        id
    }
}

/// 证书请求里的公钥：找 BIT STRING（66 字节、没有多余的位）里 04 开头的那个点。
pub fn public_key(csr_pem: &str) -> Vec<u8> {
    use base64::{engine::general_purpose::STANDARD, Engine};
    let body: String = csr_pem.lines().filter(|l| !l.starts_with("--")).collect();
    let der = STANDARD.decode(body).unwrap();
    let at = der.windows(4).position(|w| w == [0x03, 0x42, 0x00, 0x04]).unwrap() + 3;
    der[at..at + 65].to_vec()
}
