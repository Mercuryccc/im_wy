//! 握手时查对方的证书（docs/design/降级状态机.md §4.1）：证书链和扩展用途、有效期（过期不超过 3 天的也接受）、
//! 吊销列表、SAN 里的用户和设备在不在地址表里、主动连接时是不是要找的那台。只用 TLS 1.3，不恢复会话。

use std::collections::HashSet;
use std::sync::{Arc, RwLock};
use std::time::Duration;

use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
use rustls::client::{verify_server_cert_signed_by_trust_anchor, Resumption};
use rustls::crypto::{ring as provider, verify_tls13_signature, CryptoProvider, WebPkiSupportedAlgorithms};
use rustls::pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer, ServerName, UnixTime};
use rustls::server::danger::{ClientCertVerified, ClientCertVerifier};
use rustls::server::{NoServerSessionStorage, ParsedCertificate, WebPkiClientVerifier};
use rustls::{
    CertificateError, ClientConfig, DigitallySignedStruct, DistinguishedName, Error, RootCertStore, ServerConfig, SignatureScheme,
};

use super::der::{cert_info, CertInfo};
use super::identity::Identity;
use super::PeerRef;

/// 过期不超过 3 天的证书也接受：降级期间没法续期。
pub const GRACE_SECS: i64 = 3 * 86_400;

/// 地址表里的终端和吊销列表，前端给；连接建好以后换了名单也按新的再查。
#[derive(Debug, Default)]
pub struct Trust(RwLock<(HashSet<PeerRef>, HashSet<String>)>);

impl Trust {
    pub fn set(&self, peers: Vec<PeerRef>, revoked: Vec<String>) {
        if let Ok(mut t) = self.0.write() {
            *t = (peers.into_iter().collect(), revoked.into_iter().map(|s| s.to_ascii_lowercase()).collect());
        }
    }

    pub fn check(&self, info: &CertInfo) -> Result<(), CertificateError> {
        let t = self.0.read().map_err(|_| CertificateError::ApplicationVerificationFailure)?;
        if t.1.contains(&info.serial) {
            return Err(CertificateError::Revoked);
        }
        if !t.0.contains(&info.peer) {
            return Err(CertificateError::ApplicationVerificationFailure);
        }
        Ok(())
    }

    pub fn knows(&self, peer: &PeerRef) -> bool {
        self.0.read().is_ok_and(|t| t.0.contains(peer))
    }
}

/// 只查证书链：设备证书 → 设备 CA → 根 CA，扩展用途同时含 clientAuth 和 serverAuth。
#[derive(Debug, Clone)]
pub struct Chain {
    roots: Arc<RootCertStore>,
    client: Arc<dyn ClientCertVerifier>,
    algs: WebPkiSupportedAlgorithms,
}

impl Chain {
    pub fn new(root: &CertificateDer<'_>) -> Result<Chain, String> {
        let mut roots = RootCertStore::empty();
        roots.add(root.clone().into_owned()).map_err(|e| format!("根证书不对：{e}"))?;
        let (roots, crypto) = (Arc::new(roots), crypto());
        let client = WebPkiClientVerifier::builder_with_provider(roots.clone(), crypto.clone()).build().map_err(|e| e.to_string())?;
        Ok(Chain { roots, client, algs: crypto.signature_verification_algorithms })
    }

    pub fn check(&self, cert: &CertificateDer<'_>, rest: &[CertificateDer<'_>], now: i64) -> Result<CertInfo, Error> {
        let info = cert_info(cert).ok_or(Error::InvalidCertificate(CertificateError::BadEncoding))?;
        let late = info.not_after < now && now <= info.not_after + GRACE_SECS;
        let at = UnixTime::since_unix_epoch(Duration::from_secs(if late { info.not_after } else { now }.max(0) as u64));
        self.client.verify_client_cert(cert, rest, at)?;
        verify_server_cert_signed_by_trust_anchor(&ParsedCertificate::try_from(cert)?, &self.roots, rest, at, self.algs.all)?;
        Ok(info)
    }
}

#[derive(Debug)]
struct Verifier {
    chain: Chain,
    trust: Arc<Trust>,
    /// 主动连接时要找的那台。
    expect: Option<PeerRef>,
}

impl Verifier {
    fn check(&self, cert: &CertificateDer<'_>, rest: &[CertificateDer<'_>], now: UnixTime) -> Result<(), Error> {
        let info = self.chain.check(cert, rest, now.as_secs() as i64)?;
        self.trust.check(&info)?;
        if self.expect.as_ref().is_some_and(|p| *p != info.peer) {
            return Err(CertificateError::NotValidForName.into());
        }
        Ok(())
    }

    fn signature(&self, message: &[u8], cert: &CertificateDer<'_>, dss: &DigitallySignedStruct) -> Result<HandshakeSignatureValid, Error> {
        verify_tls13_signature(message, cert, dss, &self.chain.algs)
    }
}

fn no_tls12() -> Result<HandshakeSignatureValid, Error> {
    Err(Error::General("只支持 TLS 1.3".into()))
}

impl ServerCertVerifier for Verifier {
    fn verify_server_cert(
        &self,
        cert: &CertificateDer<'_>,
        rest: &[CertificateDer<'_>],
        _name: &ServerName<'_>,
        _ocsp: &[u8],
        now: UnixTime,
    ) -> Result<ServerCertVerified, Error> {
        self.check(cert, rest, now).map(|()| ServerCertVerified::assertion())
    }
    fn verify_tls12_signature(&self, _: &[u8], _: &CertificateDer<'_>, _: &DigitallySignedStruct) -> Result<HandshakeSignatureValid, Error> {
        no_tls12()
    }
    fn verify_tls13_signature(&self, m: &[u8], c: &CertificateDer<'_>, d: &DigitallySignedStruct) -> Result<HandshakeSignatureValid, Error> {
        self.signature(m, c, d)
    }
    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        self.chain.algs.supported_schemes()
    }
}

impl ClientCertVerifier for Verifier {
    fn root_hint_subjects(&self) -> &[DistinguishedName] {
        &[]
    }
    fn verify_client_cert(&self, cert: &CertificateDer<'_>, rest: &[CertificateDer<'_>], now: UnixTime) -> Result<ClientCertVerified, Error> {
        self.check(cert, rest, now).map(|()| ClientCertVerified::assertion())
    }
    fn verify_tls12_signature(&self, _: &[u8], _: &CertificateDer<'_>, _: &DigitallySignedStruct) -> Result<HandshakeSignatureValid, Error> {
        no_tls12()
    }
    fn verify_tls13_signature(&self, m: &[u8], c: &CertificateDer<'_>, d: &DigitallySignedStruct) -> Result<HandshakeSignatureValid, Error> {
        self.signature(m, c, d)
    }
    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        self.chain.algs.supported_schemes()
    }
}

/// rustls 从 0.23.48 起把 ring 标成弃用，原因只是它没有抗量子的密钥交换；P-256 证书和 TLS 1.3 不受影响。
/// 换成 aws-lc-rs 要多带一套 C 和汇编源码，换不换单独定。
#[allow(deprecated)]
fn crypto() -> Arc<CryptoProvider> {
    Arc::new(provider::default_provider())
}

/// 本机出示的证书和私钥、查对方用的校验器。没有证书时不能直连。
fn parts(id: &Identity, trust: &Arc<Trust>, expect: Option<PeerRef>) -> Result<(Arc<Verifier>, Vec<CertificateDer<'static>>, PrivateKeyDer<'static>), String> {
    let (cert, keys) = id.cert.as_ref().zip(id.keys()).ok_or("本机没有设备证书")?;
    let verifier = Verifier { chain: Chain::new(&cert.root)?, trust: trust.clone(), expect };
    Ok((Arc::new(verifier), cert.chain.clone(), PrivatePkcs8KeyDer::from(keys.pkcs8().to_vec()).into()))
}

pub fn client_config(id: &Identity, trust: &Arc<Trust>, to: PeerRef) -> Result<Arc<ClientConfig>, String> {
    let (verifier, chain, key) = parts(id, trust, Some(to))?;
    let mut config = ClientConfig::builder_with_provider(crypto())
        .with_protocol_versions(&[&rustls::version::TLS13])
        .map_err(|e| e.to_string())?
        .dangerous() // 名字叫 dangerous 只因为换了校验器：上面的校验比默认的更严
        .with_custom_certificate_verifier(verifier)
        .with_client_auth_cert(chain, key)
        .map_err(|e| e.to_string())?;
    config.resumption = Resumption::disabled();
    config.enable_sni = false;
    Ok(Arc::new(config))
}

pub fn server_config(id: &Identity, trust: &Arc<Trust>) -> Result<Arc<ServerConfig>, String> {
    let (verifier, chain, key) = parts(id, trust, None)?;
    let mut config = ServerConfig::builder_with_provider(crypto())
        .with_protocol_versions(&[&rustls::version::TLS13])
        .map_err(|e| e.to_string())?
        .with_client_cert_verifier(verifier)
        .with_single_cert(chain, key)
        .map_err(|e| e.to_string())?;
    config.session_storage = Arc::new(NoServerSessionStorage {});
    config.send_tls13_tickets = 0;
    Ok(Arc::new(config))
}
