/** 公告几处的写法：摘要、发布前预览、路径。 */
import { mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { track } from '../../test/support'

vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { view: ref('notices'), noticesPath: ref('88') }
})
const h = vi.hoisted(() => ({ down: false, blocked: vi.fn() }))
vi.mock('../../im/direct', () => ({ needsServer: (name: string) => `${name}需要服务器，恢复后可用`, blockedOffline: (text: string) => (h.blocked(text), h.down) }))
vi.mock('../../files/links', () => ({ openLink: vi.fn() }))
vi.mock('../../im/transfers', () => ({ downloadFile: vi.fn() }))
vi.mock('../../preview/state', () => ({ openPreview: vi.fn() }))
vi.mock('../state', async () => {
  const { shallowRef } = await import('vue')
  return { ack: vi.fn(), composeOptions: shallowRef(), loadDetail: vi.fn(), detail: shallowRef({ status: 'loading' }) }
})
const { view } = (await import('../../im/session')) as unknown as { view: { value: string } }
const { summaryText } = await import('../summary')
const { default: NoticePreview } = await import('../NoticePreview.vue')
const { default: NoticeDetail } = await import('../NoticeDetail.vue')

it('摘要取满 100 字说明后面还有，加省略号；表情按一个字算', () => {
  expect([summaryText('短的'), summaryText('字'.repeat(100)), summaryText('😀'.repeat(50))]).toEqual(['短的', `${'字'.repeat(100)}……`, '😀'.repeat(50)])
})

it('发布前预览只有一个关闭按钮', async () => {
  const w = track(mount(NoticePreview, { props: { form: { title: '放假安排', important: false, kind: 'all', body: '<p>正文</p>', files: [] } as never, dept: '综合办公室', publisher: '王强' } }))
  expect(w.findAll('.mdf button').map((b) => b.text())).toEqual(['关闭'])
  await w.get('.mdf button').trigger('click')
  expect(w.emitted('close')).toHaveLength(1)
})

it('附件的名称里去掉改变显示方向的控制符', async () => {
  const { detail } = await import('../state')
  detail.value = { status: 'ready', notice: { id: 88, title: '放假安排', scope_kind: 'all', body_html: '', recipient_count: 1, publisher: { id: 9, display_name: '王强' }, publish_dept: { id: 1, name: '综合办公室' }, published_at: '2027-01-11T02:20:00Z', attachments: [{ file: { id: 5, name: '工资表\u202excod.exe', size: 10 } }] } } as never
  const w = track(mount(NoticeDetail))
  expect([w.html().includes('工资表xcod.exe'), w.html().includes('\u202e')]).toEqual([true, false])
  detail.value = { status: 'loading' } as never
})

it('公告详情的路径从工作台开始，点了回工作台；服务器连不上时说明原因，不跳过去', async () => {
  const w = track(mount(NoticeDetail))
  expect(w.get('.crb').text().replace(/\s+/g, ' ')).toBe('工作台 / 公告 / 公告详情')
  h.down = true
  await w.get('.crb button').trigger('click')
  expect([view.value, h.blocked.mock.lastCall]).toEqual(['notices', ['工作台需要服务器，恢复后可用']])
  h.down = false
  await w.get('.crb button').trigger('click')
  expect(view.value).toBe('workbench')
})
