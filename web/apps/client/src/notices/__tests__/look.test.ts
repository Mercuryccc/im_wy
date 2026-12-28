/** 公告几处的写法：摘要、发布前预览、路径。 */
import { mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { track } from '../../test/support'

vi.mock('../../im/session', async () => ({ view: (await import('vue')).ref('notices') }))
vi.mock('../../files/links', () => ({ openLink: vi.fn() }))
vi.mock('../../im/transfers', () => ({ downloadFile: vi.fn() }))
vi.mock('../../preview/state', () => ({ openPreview: vi.fn() }))
vi.mock('../route', () => ({ go: vi.fn() }))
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

it('公告详情的路径从工作台开始，点了回工作台', async () => {
  const w = track(mount(NoticeDetail))
  expect(w.get('.crb').text().replace(/\s+/g, ' ')).toBe('工作台 / 公告 / 公告详情')
  await w.get('.crb button').trigger('click')
  expect(view.value).toBe('workbench')
})
