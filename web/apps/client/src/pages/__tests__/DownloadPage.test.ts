import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, type ImClient } from '@im/core'
import type { ClientDownloadsResponse } from '@im/protocol'
import DownloadPage from '../DownloadPage.vue'

const root_ca = { cert_url: 'http://im.local/ca/root.crt', guide_url: 'http://im.local/ca', sha256_fingerprint: '3A:7F:C2', subject: 'CN=内网根证书', not_after: '2036-12-20T00:00:00.000Z' }
const windows = { platform: 'windows', name: 'Windows 客户端', version: '1.0.4', file_name: 'im.msi', size: 10 * 1024 * 1024, sha256: '4b1d', url: '/api/v1/client/files/im.msi', pub_date: '2027-02-20T08:00:00.000Z', min_os: 'Windows 10 / 11' }

function open(get: () => Promise<ClientDownloadsResponse>) {
  return mount(DownloadPage, { props: { client: { rest: { resolveUrl: (p: string) => p, get } } as unknown as ImClient } })
}

beforeEach(() => vi.stubGlobal('fetch', async () => new Response('{"status":"ready"}')))
afterEach(() => vi.unstubAllGlobals())

describe('下载页', () => {
  it('列出已发布的安装包、根证书和文档，没有的不显示', async () => {
    const w = open(async () => ({ packages: [windows], root_ca, docs: [] }))
    await flushPromises()
    const pkg = w.get('[data-test=pkg-windows]')
    expect(pkg.text()).toContain('版本 1.0.4 · 支持 Windows 10 / 11')
    expect(pkg.get('a').attributes('href')).toContain(windows.url)
    expect(w.find('[data-test=pkg-android]').exists()).toBe(false)
    expect(w.get('a[download="root.crt"]').attributes('href')).toBe(root_ca.cert_url)
    expect(w.text()).toContain(root_ca.sha256_fingerprint)
    expect(w.findAll('.fp code wbr')).toHaveLength(2)
    expect(w.get('.fp').text()).toContain('要和信息技术部门公布的一致，不要只和本页比')
    expect(w.findAll('.fp a').map((a) => [a.text(), a.attributes('href')])).toEqual([['怎么核对指纹', root_ca.guide_url]])
    expect([w.text().includes('内网根证书'), w.text().includes('CN=')]).toEqual([true, false])
    expect(w.text()).not.toContain('接入文档')
    w.unmount()
  })

  it('一个安装包都没发布时说明可以用浏览器', async () => {
    const w = open(async () => ({ packages: [], root_ca, docs: [] }))
    await flushPromises()
    expect(w.text()).toContain('还没有发布安装包')
    w.unmount()
  })

  it('取不到时显示原因，点重试再取', async () => {
    const get = vi.fn<() => Promise<ClientDownloadsResponse>>()
      .mockRejectedValueOnce(new ApiError(429, 'rate_limited', '请求太频繁，请稍后再试'))
      .mockResolvedValueOnce({ packages: [windows], root_ca, docs: [] })
    const w = open(get)
    await flushPromises()
    expect(w.get('[role=alert]').text()).toContain('请求太频繁')
    await w.get('[role=alert] button').trigger('click')
    await flushPromises()
    expect(w.find('[role=alert]').exists()).toBe(false)
    expect(w.find('[data-test=pkg-windows]').exists()).toBe(true)
    w.unmount()
  })
})
