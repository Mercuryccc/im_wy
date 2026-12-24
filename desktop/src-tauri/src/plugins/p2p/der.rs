//! 直连用到的一点 ASN.1 DER：拼证书请求（PKCS#10），读证书里的序列号、有效期、公钥和 SAN 里的 URI。
//! 证书链、签名和扩展用途由 rustls 校验；这里只取字段，读不出就当证书不对。

use base64::{engine::general_purpose::STANDARD as B64, Engine};

use super::PeerRef;

const SEQUENCE: u8 = 0x30;
const INTEGER: u8 = 0x02;
const BIT_STRING: u8 = 0x03;
const OCTET_STRING: u8 = 0x04;
const URI: u8 = 0x86;
const EC_PUBLIC_KEY: &[u8] = &[0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01];
const PRIME256V1: &[u8] = &[0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07];
/// ecdsa-with-SHA256
pub const ECDSA_SHA256: &[u8] = &[0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x04, 0x03, 0x02];
const SUBJECT_ALT_NAME: &[u8] = &[0x55, 0x1d, 0x11];

/// 标签 + 长度 + 内容。
pub fn tlv(tag: u8, parts: &[&[u8]]) -> Vec<u8> {
    let len: usize = parts.iter().map(|p| p.len()).sum();
    let mut out = vec![tag];
    if len < 0x80 {
        out.push(len as u8);
    } else {
        let bytes = len.to_be_bytes();
        let head = &bytes[bytes.iter().position(|b| *b != 0).unwrap_or(0)..];
        out.push(0x80 | head.len() as u8);
        out.extend_from_slice(head);
    }
    for p in parts {
        out.extend_from_slice(p);
    }
    out
}

pub fn sequence(parts: &[&[u8]]) -> Vec<u8> {
    tlv(SEQUENCE, parts)
}

pub fn bit_string(bytes: &[u8]) -> Vec<u8> {
    tlv(BIT_STRING, &[&[0], bytes])
}

/// P-256 公钥（65 字节的点）的 SubjectPublicKeyInfo。
pub fn spki(point: &[u8]) -> Vec<u8> {
    sequence(&[&sequence(&[EC_PUBLIC_KEY, PRIME256V1]), &bit_string(point)])
}

/// 证书请求。Subject 和扩展都留空：服务端按登录的终端填，请求里写了也不看（offline.md「证书」）。
pub fn csr(point: &[u8], sign: impl FnOnce(&[u8]) -> Result<Vec<u8>, String>) -> Result<String, String> {
    let info = sequence(&[&tlv(INTEGER, &[&[0]]), &sequence(&[]), &spki(point), &tlv(0xa0, &[])]);
    let sig = sign(&info)?;
    Ok(pem("CERTIFICATE REQUEST", &sequence(&[&info, &sequence(&[ECDSA_SHA256]), &bit_string(&sig)])))
}

pub fn pem(label: &str, der: &[u8]) -> String {
    let text = B64.encode(der);
    let mut out = format!("-----BEGIN {label}-----\n");
    for line in text.as_bytes().chunks(64) {
        out.extend(line.iter().map(|b| *b as char));
        out.push('\n');
    }
    out + &format!("-----END {label}-----\n")
}

/// 从头读一项，返回标签和内容，`input` 移到下一项。
fn next<'a>(input: &mut &'a [u8]) -> Option<(u8, &'a [u8])> {
    let (&tag, rest) = input.split_first()?;
    let (&first, mut rest) = rest.split_first()?;
    let mut len = first as usize;
    if first >= 0x80 {
        let count = (first & 0x7f) as usize;
        if count == 0 || count > 4 || rest.len() < count {
            return None;
        }
        len = rest[..count].iter().fold(0, |n, b| (n << 8) | *b as usize);
        rest = &rest[count..];
    }
    if rest.len() < len {
        return None;
    }
    let (body, tail) = rest.split_at(len);
    *input = tail;
    Some((tag, body))
}

fn expect<'a>(input: &mut &'a [u8], tag: u8) -> Option<&'a [u8]> {
    next(input).filter(|(t, _)| *t == tag).map(|(_, body)| body)
}

/// 证书里要用到的字段。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CertInfo {
    /// 小写十六进制，至少 32 位，写法同服务端。
    pub serial: String,
    /// 生效、到期时间，Unix 秒。
    pub not_before: i64,
    pub not_after: i64,
    /// 65 字节的 P-256 公钥。
    pub public_key: Vec<u8>,
    pub peer: PeerRef,
}

/// 读设备证书。SAN 里必须正好一个用户和一个设备。
pub fn cert_info(der: &[u8]) -> Option<CertInfo> {
    let mut cert = expect(&mut &der[..], SEQUENCE)?;
    let mut tbs = expect(&mut cert, SEQUENCE)?;
    expect(&mut tbs, 0xa0)?; // 版本：有扩展的一定是第 3 版
    let mut serial: String = expect(&mut tbs, INTEGER)?.iter().skip_while(|b| **b == 0).map(|b| format!("{b:02x}")).collect();
    while serial.len() < 32 {
        serial.insert(0, '0');
    }
    expect(&mut tbs, SEQUENCE)?; // 签名算法
    expect(&mut tbs, SEQUENCE)?; // 签发者
    let mut validity = expect(&mut tbs, SEQUENCE)?;
    let not_before = time(next(&mut validity)?)?;
    let not_after = time(next(&mut validity)?)?;
    expect(&mut tbs, SEQUENCE)?; // 主体
    let mut key = expect(&mut tbs, SEQUENCE)?;
    let alg = expect(&mut key, SEQUENCE)?;
    let (&unused, point) = expect(&mut key, BIT_STRING)?.split_first()?;
    if alg != [EC_PUBLIC_KEY, PRIME256V1].concat() || unused != 0 || point.len() != 65 {
        return None;
    }
    let mut users = Vec::new();
    let mut devices = Vec::new();
    while let Some((tag, body)) = next(&mut tbs) {
        if tag != 0xa3 {
            continue;
        }
        let mut list = expect(&mut &body[..], SEQUENCE)?;
        while !list.is_empty() {
            let mut ext = expect(&mut list, SEQUENCE)?;
            if expect(&mut ext, 0x06)? != SUBJECT_ALT_NAME {
                continue;
            }
            let (tag, mut value) = next(&mut ext)?;
            if tag != OCTET_STRING {
                value = expect(&mut ext, OCTET_STRING)?; // 前面一项是“关键扩展”标记
            }
            let mut names = expect(&mut &value[..], SEQUENCE)?;
            while !names.is_empty() {
                let (tag, name) = next(&mut names)?;
                let name = if tag == URI { std::str::from_utf8(name).ok()? } else { continue };
                if let Some(id) = name.strip_prefix("urn:im:user:") {
                    users.push(id.parse::<i64>().ok().filter(|n| *n > 0)?);
                } else if let Some(id) = name.strip_prefix("urn:im:device:") {
                    devices.push(id.to_string());
                }
            }
        }
    }
    if users.len() != 1 || devices.len() != 1 || devices[0].is_empty() {
        return None;
    }
    let peer = PeerRef { user_id: users[0], device_id: devices.remove(0) };
    Some(CertInfo { serial, not_before, not_after, public_key: point.to_vec(), peer })
}

/// UTCTime（两位年）或 GeneralizedTime（四位年），都要以 Z 结尾。
fn time((tag, body): (u8, &[u8])) -> Option<i64> {
    let text = std::str::from_utf8(body).ok()?.strip_suffix('Z')?;
    if !text.bytes().all(|b| b.is_ascii_digit()) {
        return None;
    }
    let full = match (tag, text.len()) {
        (0x17, 12) => format!("{}{text}", if &text[..2] < "50" { "20" } else { "19" }),
        (0x18, 14) => text.to_string(),
        _ => return None,
    };
    let n = |a: usize, b: usize| full[a..b].parse::<i64>().unwrap_or(0);
    let (month, day) = (n(4, 6), n(6, 8));
    if !(1..=12).contains(&month) || !(1..=31).contains(&day) {
        return None;
    }
    // 从 1970-01-01 起的天数：把 3 月当一年的开头，闰日就落在年末
    let (y, m) = if month > 2 { (n(0, 4), month - 3) } else { (n(0, 4) - 1, month + 9) };
    let days = 365 * y + y.div_euclid(4) - y.div_euclid(100) + y.div_euclid(400) + (153 * m + 2) / 5 + day - 1 - 719_468;
    Some(days * 86_400 + n(8, 10) * 3600 + n(10, 12) * 60 + n(12, 14))
}

/// Unix 秒写成 `2026-12-23T08:00:00Z`。
pub fn rfc3339(secs: i64) -> String {
    let (days, rest) = (secs.div_euclid(86_400) + 719_468, secs.rem_euclid(86_400));
    let era = days.div_euclid(146_097);
    let doe = days.rem_euclid(146_097);
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let (day, month) = (doy - (153 * mp + 2) / 5 + 1, if mp < 10 { mp + 3 } else { mp - 9 });
    let year = era * 400 + yoe + i64::from(month <= 2);
    format!("{year:04}-{month:02}-{day:02}T{:02}:{:02}:{:02}Z", rest / 3600, rest / 60 % 60, rest % 60)
}
