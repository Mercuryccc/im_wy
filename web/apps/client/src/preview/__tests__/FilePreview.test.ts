import { mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { resizeObservers, useFakeLayout } from '../../test/support'

vi.mock('../../files/SendDialog.vue', () => ({ default: { render: () => null } }))
vi.mock('../../client', () => ({ im: {} }))
vi.mock('../../im/session', async () => ({ meId: (await import('vue')).ref(9) }))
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
const { reload, state, target } = await import('../state')
const { spaces } = await import('../../files/space-names')
const { default: FilePreview } = await import('../FilePreview.vue')

useFakeLayout(596)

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

it('图片适应窗口：右侧面板打开、收起后按新的大小重算；自己缩放过的不变', async () => {
  let room = 900
  vi.spyOn(Element.prototype, 'clientWidth', 'get').mockImplementation(() => room)
  state.value = { at: 'image', url: 'blob:x' }
  const w = mount(FilePreview)
  const img = w.get('img')
  Object.defineProperties(img.element, { naturalWidth: { value: 1600 }, naturalHeight: { value: 900 } })
  await img.trigger('load')
  const resize = async (to: number) => {
    room = to
    resizeObservers().at(-1)!([])
    await nextTick()
  }
  const shown = () => [w.get('.zl').text(), img.element.style.width]
  expect(shown()).toEqual(['53%', '848px'])
  await resize(540)
  expect(shown()).toEqual(['30%', '480px'])
  await w.get('[aria-label="放大"]').trigger('click')
  await resize(900)
  expect(shown()[0]).toBe('50%')
  await w.get('.zl').trigger('click')
  expect(shown()).toEqual(['53%', '848px'])
  w.unmount()
})

it('文件已经看不到了：说明原因，不给点了也没用的下载和发到会话', async () => {
  const buttons = (at: string) => {
    state.value = { at, reason: '无权访问，或文件已删除' } as never
    const w = mount(FilePreview)
    const shown = ['下载', '发到会话'].filter((t) => w.findAll('.btn').some((b) => b.text() === t))
    w.unmount()
    return shown
  }
  expect([buttons('none'), buttons('gone')]).toEqual([['下载', '发到会话'], []])
})

it('不能预览的说明：打不开的不写“请下载查看”，写能怎么办', () => {
  const tip = (more: object) => {
    state.value = { at: 'none', reason: '打不开', ...more } as never
    const w = mount(FilePreview)
    const shown = w.text()
    w.unmount()
    return [shown.includes('请下载查看'), shown.includes('请上传的人重新上传')]
  }
  expect([tip({}), tip({ tip: '可以下载后用其他软件试试，或请上传的人重新上传' })]).toEqual([[true, false], [false, true]])
})

it('从出处打开：空间列表晚到，标题下面的“某某的个人空间”换成“我的文件”', async () => {
  target.value = { file: { id: 2, name: '报销说明.pdf' }, space: { id: 40, name: '王强的个人空间' }, library: true }
  const w = mount(FilePreview)
  expect(w.text()).toContain('王强的个人空间')
  spaces.value = [{ id: 40, kind: 'personal', name: '王强的个人空间', owner: { id: 9 } }] as never
  await nextTick()
  expect([w.text().includes('我的文件'), w.text().includes('王强的个人空间')]).toEqual([true, false])
  w.unmount()
})
