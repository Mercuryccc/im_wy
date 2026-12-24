import { mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import type { Ref } from 'vue'
import type { FileAnswerVM } from '../file-ask'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({
  ask: vi.fn(),
  again: vi.fn(),
  stop: vi.fn(),
  answers: undefined as unknown as Ref<FileAnswerVM[]>,
  busy: undefined as unknown as Ref<boolean>,
  problem: undefined as unknown as Ref<string | undefined>,
}))
vi.mock('../file-ask', async () => {
  const { ref } = await import('vue')
  h.answers = ref([])
  h.busy = ref(false)
  return { QUESTION_MAX: 2000, useFileAsk: () => h }
})
vi.mock('../../im/ai', async () => {
  const { ref } = await import('vue')
  h.problem = ref()
  const model = { name: 'qwen', provider: '', is_public: false }
  return { PUBLIC_NOTE: '', mayUsePublic: () => false, useAiStatus: () => undefined, aiProblem: () => h.problem.value, aiStatus: ref({ features: [{ feature: 'kb', model }] }) }
})
vi.mock('../../files/links', () => ({ openLink: vi.fn() }))
vi.mock('../../im/notify', () => ({ toast: vi.fn() }))
vi.mock('../../im/prefs', () => ({ prefs: { sendKey: 'enter' } }))
vi.mock('../../preview/state', async () => ({ jump: (await import('vue')).shallowRef() }))

const { jump } = await import('../../preview/state')
const { default: FileAsk } = await import('../FileAsk.vue')

const src = (no: number, page?: number) => ({ no, file_id: 5601, file_name: 'a.pdf', space_id: 1, space_name: '', page, snippet: '……' })
const answer = (more: Partial<FileAnswerVM>): FileAnswerVM => ({ key: 0, question: '住宿标准？', text: '', caption: '由 AI 生成，仅供参考', sources: [], retry: false, ...more })
const open = () => track(mount(FileAsk, { props: { fileId: 5601 }, attachTo: document.body }))

beforeEach(() => {
  vi.resetAllMocks()
  h.answers.value = []
  h.busy.value = false
  h.problem.value = jump.value = undefined
})

it('回车发问，发起了才清空；上一个没答完时不给发', async () => {
  const w = open()
  expect(w.get('.inh .tg').text()).toBe('内网平台 · qwen')
  const ta = w.get('textarea')
  await ta.setValue('住宿标准？')
  await ta.trigger('keydown', { key: 'Enter', isComposing: true })
  expect(h.ask).not.toHaveBeenCalled()
  await ta.trigger('keydown', { key: 'Enter' })
  expect([h.ask.mock.calls, ta.element.value]).toEqual([[['住宿标准？']], '住宿标准？'])
  h.ask.mockReturnValue(true)
  await w.get('.btn-p').trigger('click')
  expect(ta.element.value).toBe('')
  h.busy.value = true
  await w.vm.$nextTick()
  expect([w.find('.btn-p').exists(), w.get('.sd').text()]).toEqual([false, '答完再问下一个'])
})

it('点出处、点回答里的编号都跳到那一页；没有页码的只写明', async () => {
  h.answers.value = [answer({ text: '分档 [2]', sources: [src(1, 3), src(2, 5), src(3)] })]
  const w = open()
  expect(w.findAll('.cite').map((c) => c.text())).toEqual(['1第 3 页', '2第 5 页'])
  expect(w.get('.cts > .cap').text()).toContain('没有页码')
  await w.get('.cite').trigger('click')
  expect([jump.value, w.findAll('.cite').map((c) => c.attributes('aria-pressed'))]).toEqual([{ page: 3 }, ['true', 'false']])
  await w.get('[data-cite="2"]').trigger('click')
  expect([jump.value, w.findAll('.cite').map((c) => c.attributes('aria-pressed'))]).toEqual([{ page: 5 }, ['false', 'true']])
})

it('生成中能停；没答成能再问；用不了时只写原因，答过的还在', async () => {
  h.answers.value = [answer({ status: '正在生成…' })]
  const w = open()
  await w.get('.op').trigger('click')
  expect([w.get('.op').text(), h.stop.mock.calls]).toEqual(['停止生成', [[0]]])
  h.answers.value = [answer({ problem: '生成中断，请重试', retry: true })]
  await w.vm.$nextTick()
  await w.get('.op').trigger('click')
  expect([w.get('.op').text(), h.again.mock.calls]).toEqual(['再问一次', [[0]]])
  h.problem.value = '恢复连接后可用'
  await w.vm.$nextTick()
  expect([w.find('textarea').exists(), w.find('.op').exists(), w.get('.askf').text(), w.get('.q').text()]).toEqual([false, false, '恢复连接后可用', '住宿标准？'])
})
