import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { track, useFakeLayout } from '../../test/support'

const h = vi.hoisted(() => ({ open: vi.fn() }))
vi.mock('../PdfPage.vue', () => ({ default: { render: () => null } }))
vi.mock('../pdf', () => ({ CSS_UNITS: 1, destPage: vi.fn(), problemOf: () => 'broken', openPdf: h.open }))
vi.mock('../state', async () => ({ jump: (await import('vue')).shallowRef(), pdfFailed: vi.fn() }))
const { default: PdfView } = await import('../PdfView.vue')

useFakeLayout(600)
beforeEach(() => {
  const page = { getViewport: () => ({ width: 600, height: 800 }) }
  h.open.mockResolvedValue({ doc: { numPages: 2, getPage: async () => page }, close: vi.fn() })
})

it.each([
  ['在返回按钮上', '<button id="at"></button>', true],
  ['在“问这份文件”的输入框里', '<aside class="ask"><textarea id="at"></textarea></aside>', false],
  ['在面板的按钮上', '<aside class="ask"><button id="at"></button></aside>', false],
  ['在“发到会话”弹窗里', '<div class="mdl"><input id="at"></div>', false],
])('打开后焦点移到文件内容，正在别处操作的不打断：%s', async (_, html, moves) => {
  const box = document.body.appendChild(document.createElement('div'))
  box.innerHTML = html
  document.getElementById('at')!.focus()
  const w = track(mount(PdfView, { props: { src: {} as never, converted: false }, attachTo: document.body }))
  await flushPromises()
  expect(document.activeElement).toBe(moves ? w.get('[aria-label="文件内容"]').element : document.getElementById('at'))
  box.remove()
})
