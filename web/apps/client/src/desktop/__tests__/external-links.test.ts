/** 页面上 5 处外部链接都接到了公用的打开函数：桌面端用系统默认浏览器，浏览器端照旧交给浏览器。 */
import { mount, type VueWrapper } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ desktop: false, invoke: vi.fn() }))
vi.mock('../bridge', async (importOriginal) => ({ ...(await importOriginal<typeof import('../bridge')>()), isDesktop: () => h.desktop, invoke: h.invoke }))

const SITE = 'https://other.example/a?b=1'
const DOWNLOAD = 'https://im.example/client/im.msi'
vi.mock('../../preview/pdf', () => ({
  AnnotationMode: { ENABLE: 1 },
  TextLayer: class {
    render = () => Promise.resolve()
    cancel = () => {}
  },
  pageLinks: () => Promise.resolve([{ href: 'https://other.example/a?b=1', box: { left: '0%', top: '0%', width: '10%', height: '10%' } }]),
}))

const { canOpenAdmin, connection, filesPath, view } = await import('../../im/session')
const { upgradeInfo } = await import('../../im/upgrade')
const { openLink } = await import('../../files/links')
const { default: MessageRow } = await import('../../chat/MessageRow.vue')
const { default: NoticeBody } = await import('../../notices/NoticeBody')
const { default: PdfPage } = await import('../../preview/PdfPage.vue')
const { default: ConnectionBar } = await import('../../shell/ConnectionBar.vue')
const { default: NavRail } = await import('../../shell/NavRail.vue')

function message(mine: boolean, href: string): VueWrapper {
  const vm = {
    kind: 'message', key: 'm1', seq: 1, mine, senderId: 21, senderKind: 'user', senderName: '李娜', roleTag: '', tag: '', time: '10:00',
    text: href, segments: [{ type: 'link', text: href, href }], summary: '', file: undefined, quote: undefined, read: undefined,
    state: undefined, error: undefined, canQuote: false, canRecall: false, recallDeadline: undefined, recallWindowMs: 120_000, createdAt: 0,
  } as const
  const props = { vm, avatarOf: () => undefined, nameOf: () => undefined, highlight: false, now: 0, onOpenLink: openLink }
  return mount(MessageRow, { props: props as never })
}

const page = {
  getViewport: () => ({ width: 200, height: 200 }),
  render: () => ({ promise: Promise.resolve(), cancel: () => {} }),
  streamTextContent: () => undefined,
  cleanup: () => {},
}

const places: Array<[string, string, () => VueWrapper]> = [
  ['别人消息里的网址', SITE, () => message(false, SITE)],
  ['本人消息里的网址', SITE, () => message(true, SITE)],
  ['公告正文里的链接', SITE, () => mount(NoticeBody, { props: { html: `<p><a href="${SITE}"><b>链接</b></a></p>` } })],
  ['PDF 预览里的链接', SITE, () => mount(PdfPage, { props: { doc: { getPage: () => Promise.resolve(page) } as never, n: 1, scale: 1 } })],
  ['管理后台入口', new URL('/admin/', location.href).href, () => mount(NavRail)],
]

/** 点链接里最里层的元素，返回默认动作有没有被拦下。 */
function press(w: VueWrapper, type: 'click' | 'auxclick', init: MouseEventInit = {}): boolean {
  const a = w.get('a[target=_blank]').element
  return !(a.querySelector('b') ?? a).dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true, ...init }))
}

beforeEach(() => {
  h.desktop = false
  h.invoke.mockReset().mockResolvedValue(undefined)
  canOpenAdmin.value = true
  connection.value = 'online'
})

describe.each(places)('%s', (_name, url, make) => {
  it('桌面端单击、Ctrl 点击、中键都用系统默认浏览器打开', async () => {
    h.desktop = true
    const w = track(make())
    await vi.waitFor(() => expect(w.find('a[target=_blank]').exists()).toBe(true))
    expect(h.invoke).not.toHaveBeenCalled()
    expect([press(w, 'click'), press(w, 'click', { ctrlKey: true }), press(w, 'auxclick', { button: 1 })]).toEqual([true, true, true])
    expect(h.invoke.mock.calls).toEqual(Array(3).fill(['open_external', { url }]))
    expect(press(w, 'auxclick', { button: 2 })).toBe(false)
    expect(h.invoke).toHaveBeenCalledTimes(3)
  })

  it('浏览器端不拦', async () => {
    const w = track(make())
    await vi.waitFor(() => expect(w.find('a[target=_blank]').exists()).toBe(true))
    expect([press(w, 'click'), press(w, 'click', { ctrlKey: true }), press(w, 'auxclick', { button: 1 })]).toEqual([false, false, false])
    expect(h.invoke).not.toHaveBeenCalled()
  })
})

it('版本过低提示里的安装包地址：只有桌面端有，用系统默认浏览器打开', () => {
  h.desktop = true
  connection.value = 'upgrade-required'
  upgradeInfo.value = { latest_version: '1.0.4', download_url: DOWNLOAD } as never
  const w = track(mount(ConnectionBar))
  expect([press(w, 'click'), press(w, 'auxclick', { button: 1 })]).toEqual([true, true])
  expect(h.invoke.mock.calls).toEqual(Array(2).fill(['open_external', { url: DOWNLOAD }]))
})

it('本服务器的文件库链接在桌面端仍在应用内打开，中键也一样', () => {
  h.desktop = true
  const w = track(message(false, new URL('/spaces/3/entries/901', location.href).href))
  for (const init of [{ type: 'click' as const }, { type: 'auxclick' as const, button: 1 }]) {
    view.value = 'messages'
    expect(press(w, init.type, init)).toBe(true)
    expect([view.value, filesPath.value]).toEqual(['files', '3/entry/901'])
  }
  expect(h.invoke).not.toHaveBeenCalled()
})
