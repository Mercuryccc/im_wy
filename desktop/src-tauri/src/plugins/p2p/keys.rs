//! 设备密钥：ECDSA P-256。在本机生成，用来申请证书、TLS 握手和给消息签名，不离开本机。

use ring::rand::SystemRandom;
use ring::signature::{EcdsaKeyPair, KeyPair, ECDSA_P256_SHA256_ASN1_SIGNING};

use super::der;

pub struct Keys {
    pkcs8: Vec<u8>,
    pair: EcdsaKeyPair,
}

impl Keys {
    pub fn generate() -> Result<Keys, String> {
        let doc = EcdsaKeyPair::generate_pkcs8(&ECDSA_P256_SHA256_ASN1_SIGNING, &SystemRandom::new())
            .map_err(|_| "生成设备密钥失败")?;
        Keys::from_pkcs8(doc.as_ref().to_vec())
    }

    pub fn from_pkcs8(pkcs8: Vec<u8>) -> Result<Keys, String> {
        let pair = EcdsaKeyPair::from_pkcs8(&ECDSA_P256_SHA256_ASN1_SIGNING, &pkcs8, &SystemRandom::new())
            .map_err(|e| format!("设备密钥读不出：{e}"))?;
        Ok(Keys { pkcs8, pair })
    }

    pub fn pkcs8(&self) -> &[u8] {
        &self.pkcs8
    }

    pub fn public_key(&self) -> &[u8] {
        self.pair.public_key().as_ref()
    }

    /// ECDSA P-256、SHA-256，签名值是 ASN.1 DER。
    pub fn sign(&self, data: &[u8]) -> Result<Vec<u8>, String> {
        let sig = self.pair.sign(&SystemRandom::new(), data).map_err(|_| "签名失败")?;
        Ok(sig.as_ref().to_vec())
    }

    pub fn csr(&self) -> Result<String, String> {
        der::csr(self.public_key(), |info| self.sign(info))
    }
}
