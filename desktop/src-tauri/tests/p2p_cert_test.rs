//! 直连证书：证书请求的拼法、证书里各个字段的读法，拿服务端（Go）的代码签发的样本核对。

use im_desktop::plugins::p2p::der::{self, cert_info, rfc3339};
use im_desktop::plugins::p2p::keys::Keys;
use im_desktop::plugins::p2p::PeerRef;
use ring::signature::{UnparsedPublicKey, ECDSA_P256_SHA256_ASN1};
use rustls::pki_types::{pem::PemObject, CertificateDer, CertificateSigningRequestDer};

#[test]
fn times_are_read_both_ways() {
    for (secs, text) in [(0, "1970-01-01T00:00:00Z"), (951_782_400, "2000-02-29T00:00:00Z"), (1_798_761_599, "2026-12-31T23:59:59Z"), (4_107_542_400, "2100-03-01T00:00:00Z")] {
        assert_eq!(rfc3339(secs), text);
    }
}

/// 样本是接口桩（Go）收下本程序的证书请求后签发的：证书请求 Go 认，Go 签的证书这里也认。
/// 样本里的证书请求另由联调测试（web/packages/core/integration）交给真实服务端。
#[test]
fn works_with_go_issued_certificate() {
    let f: serde_json::Value = serde_json::from_str(include_str!("fixtures/device-cert.json")).unwrap();
    let text = |k: &str| f[k].as_str().unwrap().to_string();
    let cert = CertificateDer::from_pem_slice(text("cert").as_bytes()).unwrap();
    let info = cert_info(&cert).unwrap();
    assert_eq!((info.serial.clone(), rfc3339(info.not_after)), (text("serial"), text("not_after")));
    assert_eq!(rfc3339(info.not_before), "2026-12-23T13:34:11Z");
    assert_eq!(info.peer, PeerRef { user_id: f["user_id"].as_i64().unwrap(), device_id: text("device_id") });

    // 证书请求：同一个公钥、同一个签名拼出来的和样本一字不差，签名也对得上
    let csr = CertificateSigningRequestDer::from_pem_slice(text("csr").as_bytes()).unwrap();
    let made = der::csr(&info.public_key, |body| {
        let at = csr.windows(body.len()).position(|w| w == body).expect("证书请求的内容变了，要重新取样本");
        let sig = &csr[at + body.len() + 12 + 3..];
        UnparsedPublicKey::new(&ECDSA_P256_SHA256_ASN1, &info.public_key).verify(body, sig).unwrap();
        Ok(sig.to_vec())
    });
    assert_eq!(made.unwrap(), text("csr"));
}

#[test]
fn generated_keys_sign_and_reload() {
    let keys = Keys::generate().unwrap();
    let again = Keys::from_pkcs8(keys.pkcs8().to_vec()).unwrap();
    assert_eq!(again.public_key(), keys.public_key());
    let sig = again.sign("直连消息".as_bytes()).unwrap();
    let public = UnparsedPublicKey::new(&ECDSA_P256_SHA256_ASN1, keys.public_key());
    assert!(public.verify("直连消息".as_bytes(), &sig).is_ok());
    assert!(public.verify("改过的消息".as_bytes(), &sig).is_err());
    assert!(Keys::from_pkcs8(b"broken".to_vec()).is_err());
}
