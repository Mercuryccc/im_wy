import { mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'

vi.mock('../../files/SendDialog.vue', () => ({ default: { render: () => null } }))
vi.mock('../../im/transfers', () => ({ downloadFile: vi.fn() }))
vi.mock('../state', async () => {
  const { shallowRef } = await import('vue')
  return {
    state: shallowRef({ at: 'stale' }),
    target: shallowRef({ file: { id: 1, name: 'a.pdf', size: 10 } }),
    closePreview: vi.fn(),
    pdfFailed: vi.fn(),
    reload: vi.fn(),
  }
})
const { reload } = await import('../state')
const { default: FilePreview } = await import('../FilePreview.vue')

it('页面旧了：说明原因，点了才刷新，不给重试', async () => {
  const refresh = vi.fn()
  vi.stubGlobal('location', { reload: refresh })
  const w = mount(FilePreview)
  expect(w.text()).toContain('页面已更新，请刷新后再打开')
  expect(w.text()).not.toContain('重试')
  expect(refresh).not.toHaveBeenCalled()
  await w.findAll('button').find((b) => b.text() === '刷新页面')!.trigger('click')
  expect(refresh).toHaveBeenCalledTimes(1)
  expect(reload).not.toHaveBeenCalled()
  w.unmount()
  vi.unstubAllGlobals()
})
