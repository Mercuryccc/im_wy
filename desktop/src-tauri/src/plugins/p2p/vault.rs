//! 收件目录里的文件加密存放：自动收到的图片、没有本机路径的截图（需求“本地缓存的消息和文件加密存储”）。
//! 用户自己选位置保存的文件不加密。
//!
//! 密钥由这个账号的库密钥（local.key，DPAPI 加密）派生，所以只有本机本用户读得出；库密钥丢了，这些文件和本地库一起作废。
//! 文件是 8 字节标记、16 字节随机编号，再接一块块 AES-256-GCM 密文：每块最多 512 KB 原文，前面是 12 字节随机数，
//! 后面是 16 字节校验；编号、块号和“是不是最后一块”一起参与校验：块不能对调，不能换到别的文件里，后面少了几块也看得出。
//! 空文件也有一块（内容为空）。

use std::fs::{File, OpenOptions};
use std::io::{self, Read, Seek, SeekFrom, Write};
use std::path::Path;

use ring::aead::{Aad, LessSafeKey, Nonce, UnboundKey, AES_256_GCM};
use ring::hkdf::{Salt, HKDF_SHA256};
use ring::rand::{SecureRandom, SystemRandom};

use super::files::CHUNK;
use crate::plugins::store::{ensure_key_at, write_atomic};

/// 账号目录里的这个子目录；远程擦除时一起删掉。
pub const INBOX_DIR: &str = "direct";
const MAGIC: &[u8; 8] = b"IMDIRECT";
const HEAD: u64 = 24;
const NONCE: usize = 12;
const EXTRA: u64 = NONCE as u64 + 16;

type FileId = [u8; 16];

#[derive(Clone)]
pub struct Vault(LessSafeKey);

fn random<const N: usize>() -> Result<[u8; N], String> {
    let mut out = [0; N];
    SystemRandom::new().fill(&mut out).map_err(|_| "取随机数失败")?;
    Ok(out)
}

fn aad(id: &FileId, index: u64, last: bool) -> Aad<[u8; 25]> {
    let mut out = [0; 25];
    out[..16].copy_from_slice(id);
    out[16..24].copy_from_slice(&index.to_be_bytes());
    out[24] = last.into();
    Aad::from(out)
}

fn bad(why: &str) -> io::Error {
    io::Error::new(io::ErrorKind::InvalidData, why)
}

impl Vault {
    pub fn open(account: &Path) -> Result<Vault, String> {
        let key = ensure_key_at(account)?;
        let prk = Salt::new(HKDF_SHA256, b"").extract(&key);
        let okm = prk.expand(&[b"im direct inbox v1"], &AES_256_GCM).map_err(|_| "派生密钥失败")?;
        Ok(Vault(LessSafeKey::new(UnboundKey::from(okm))))
    }

    /// 这个账号的收件目录里的文件要加解密；别处的返回空。
    pub fn in_account(account: &Path, path: &Path) -> Result<Option<Vault>, String> {
        (path.parent() == Some(&account.join(INBOX_DIR))).then(|| Vault::open(account)).transpose()
    }

    /// 同上，accounts 是放各个账号目录的地方。
    pub fn in_accounts(accounts: &Path, path: &Path) -> Result<Option<Vault>, String> {
        match path.parent().and_then(Path::parent) {
            Some(account) if account.parent() == Some(accounts) => Vault::in_account(account, path),
            _ => Ok(None),
        }
    }

    fn seal(&self, id: &FileId, index: u64, last: bool, plain: &[u8]) -> Result<Vec<u8>, String> {
        let nonce = random::<NONCE>()?;
        let mut data = plain.to_vec();
        self.0.seal_in_place_append_tag(Nonce::assume_unique_for_key(nonce), aad(id, index, last), &mut data).map_err(|_| "加密失败")?;
        Ok([&nonce[..], &data].concat())
    }

    fn unseal(&self, id: &FileId, index: u64, last: bool, sealed: &mut [u8]) -> io::Result<Vec<u8>> {
        let (nonce, data) = sealed.split_at_mut_checked(NONCE).ok_or_else(|| bad("加密的内容不全"))?;
        let nonce = Nonce::try_assume_unique_for_key(nonce).map_err(|_| bad("加密的内容不对"))?;
        let plain = self.0.open_in_place(nonce, aad(id, index, last), data).map_err(|_| bad("解不开，文件被改动过或密钥换了"))?;
        Ok(plain.to_vec())
    }

    /// 把一整段内容写成加密文件。
    pub fn put(&self, path: &Path, data: &[u8]) -> Result<(), String> {
        let id = random()?;
        let mut out = [&MAGIC[..], &id].concat();
        let last = (data.len() as u64).div_ceil(CHUNK).max(1) - 1;
        for i in 0..=last {
            let block = &data[(i * CHUNK) as usize..data.len().min(((i + 1) * CHUNK) as usize)];
            out.extend(self.seal(&id, i, i == last, block)?);
        }
        write_atomic(path, &out)
    }

    pub fn read(self, path: &Path) -> Result<Reader, String> {
        let open = || -> io::Result<Reader> {
            let mut file = File::open(path)?;
            let id = read_head(&mut file)?;
            let body = file.metadata()?.len() - HEAD;
            let (whole, rest) = (body / (CHUNK + EXTRA), body % (CHUNK + EXTRA));
            if body == 0 || (rest > 0 && rest < EXTRA) || (rest == EXTRA && whole > 0) {
                return Err(bad("加密的内容不全"));
            }
            let last = whole - u64::from(rest == 0);
            let mut reader = Reader { vault: self, file, id, size: whole * CHUNK + rest.saturating_sub(EXTRA), last, pos: 0, block: None };
            // 正好在两块之间截短的，长度看不出来，要看剩下的最后一块是不是原来的最后一块
            reader.load(last)?;
            Ok(reader)
        };
        open().map_err(|e| format!("读不到这个文件：{e}"))
    }
}

fn read_head(file: &mut File) -> io::Result<FileId> {
    let (mut magic, mut id) = ([0; 8], [0; 16]);
    file.read_exact(&mut magic)?;
    file.read_exact(&mut id)?;
    if &magic == MAGIC { Ok(id) } else { Err(bad("不是加密的文件")) }
}

/// 按原文的位置读一个加密文件。
pub struct Reader {
    vault: Vault,
    file: File,
    id: FileId,
    /// 原文长度。
    pub size: u64,
    /// 最后一块的序号。
    last: u64,
    pos: u64,
    block: Option<(u64, Vec<u8>)>,
}

impl Reader {
    fn load(&mut self, index: u64) -> io::Result<()> {
        self.file.seek(SeekFrom::Start(HEAD + index * (CHUNK + EXTRA)))?;
        let mut sealed = Vec::new();
        (&mut self.file).take(CHUNK + EXTRA).read_to_end(&mut sealed)?;
        self.block = Some((index, self.vault.unseal(&self.id, index, index == self.last, &mut sealed)?));
        Ok(())
    }
}

impl Read for Reader {
    fn read(&mut self, buf: &mut [u8]) -> io::Result<usize> {
        if self.pos >= self.size {
            return Ok(0);
        }
        let (index, at) = (self.pos / CHUNK, (self.pos % CHUNK) as usize);
        if self.block.as_ref().is_none_or(|b| b.0 != index) {
            self.load(index)?;
        }
        let rest = self.block.as_ref().and_then(|b| b.1.get(at..)).unwrap_or_default();
        let n = rest.len().min(buf.len());
        buf[..n].copy_from_slice(&rest[..n]);
        self.pos += n as u64;
        Ok(n)
    }
}

impl Seek for Reader {
    fn seek(&mut self, to: SeekFrom) -> io::Result<u64> {
        let at = match to {
            SeekFrom::Start(n) => Some(n),
            SeekFrom::Current(n) => self.pos.checked_add_signed(n),
            SeekFrom::End(n) => self.size.checked_add_signed(n),
        };
        self.pos = at.ok_or_else(|| bad("位置不对"))?;
        Ok(self.pos)
    }
}

/// 没收完的文件：一块块往后写；有 vault 时每块加密。
pub struct Part {
    file: File,
    seal: Option<(Vault, FileId)>,
    index: u64,
    size: u64,
}

impl Part {
    /// 打开没收完的部分，返回已经有多少；比整个文件还长的不是它的，从头来。加密的只认整块。
    pub fn open(path: &Path, size: u64, vault: Option<Vault>) -> Result<(Part, u64), String> {
        if let Some(dir) = path.parent() {
            std::fs::create_dir_all(dir).map_err(|e| format!("创建目录失败：{e}"))?;
        }
        // 不用追加方式打开：Windows 上那样打开的文件不能截断
        let mut file = OpenOptions::new().create(true).read(true).write(true).truncate(false).open(path).map_err(|e| format!("写不了这个位置：{e}"))?;
        let new_id = random()?;
        let mut open = || -> io::Result<(Option<FileId>, u64)> {
            let len = file.metadata()?.len();
            let id = vault.as_ref().and_then(|_| read_head(&mut file).ok());
            let (keep, have) = match (&vault, id) {
                (None, _) => (len, len),
                (Some(_), Some(_)) => {
                    let whole = (len - HEAD) / (CHUNK + EXTRA);
                    (HEAD + whole * (CHUNK + EXTRA), whole * CHUNK)
                }
                (Some(_), None) => (0, u64::MAX),
            };
            let again = have > size;
            file.set_len(if again { 0 } else { keep })?;
            file.seek(SeekFrom::End(0))?;
            if vault.is_some() && again {
                file.write_all(&[&MAGIC[..], &new_id].concat())?;
                return Ok((Some(new_id), 0));
            }
            Ok((id, if again { 0 } else { have }))
        };
        let (id, have) = open().map_err(|e| format!("写文件失败：{e}"))?;
        Ok((Part { file, seal: vault.zip(id), index: have / CHUNK, size }, have))
    }

    pub fn write(&mut self, data: &[u8]) -> Result<(), String> {
        let last = self.index * CHUNK + data.len() as u64 >= self.size;
        let done = match &self.seal {
            Some((vault, id)) => self.file.write_all(&vault.seal(id, self.index, last, data)?),
            None => self.file.write_all(data),
        };
        self.index += 1;
        done.map_err(|e| format!("写文件失败：{e}"))
    }
}
