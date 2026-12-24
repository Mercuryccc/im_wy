import { X509Certificate } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { expect, it } from 'vitest'
import type { CACertsResponse, CADeviceCertResponse } from '@im/protocol'
import { ACCOUNTS, failure, Terminal } from './harness'

/** 桌面端（Rust）拼的证书请求；同一份样本在 desktop/src-tauri/tests/p2p_tls_test.rs 里核对拼法没有变。 */
const sample = JSON.parse(
  readFileSync(new URL('../../../../desktop/src-tauri/tests/fixtures/device-cert.json', import.meta.url), 'utf8'),
) as { csr: string; cert: string }

it('直连证书：服务端认桌面端拼的证书请求，签发给登录的终端；浏览器端不能申请', async () => {
  const jia = await (await Terminal.desktop()).ready('jia')
  const { rest } = jia.client
  const ca = await rest.get<CACertsResponse>('/ca/certs')
  const res = await rest.post<CADeviceCertResponse>('/ca/device-cert', { csr: sample.csr })

  const [cert, device, root] = [res.cert, ca.device_ca_pem, ca.root_pem].map((pem) => new X509Certificate(pem)) as [X509Certificate, X509Certificate, X509Certificate]
  expect(cert.verify(device.publicKey)).toBe(true)
  expect(device.verify(root.publicKey)).toBe(true)
  expect(cert.serialNumber.toLowerCase()).toBe(res.serial)
  expect(cert.subjectAltName).toMatch(new RegExp(`^URI:urn:im:user:${ACCOUNTS.jia.id}, URI:urn:im:device:dv_[\\w-]+$`))
  // 证书里的公钥就是请求里的那个
  const key = (c: X509Certificate): string => c.publicKey.export({ type: 'spki', format: 'pem' }).toString()
  expect(key(cert)).toBe(key(new X509Certificate(sample.cert)))

  const web = await (await Terminal.browser()).ready('yi')
  expect(await failure(web.client.rest.post('/ca/device-cert', { csr: sample.csr }))).toMatchObject({ code: 'p2p_not_allowed' })
})
