import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ load: vi.fn() }))
vi.mock('../../files/state', async () => {
  const { ref, shallowRef } = await import('vue')
  return { loadSpaces: h.load, spaces: shallowRef([]), spacesStatus: ref('loading') }
})
vi.mock('../../im/session', async () => ({ meId: (await import('vue')).ref(9) }))

const files = (await import('../../files/state')) as unknown as { spaces: { value: unknown[] }; spacesStatus: { value: string } }
const { default: KbRange } = await import('../KbRange.vue')
const list = [{ id: 40, kind: 'personal', name: '王强的个人空间', owner: { id: 9 } }, { id: 3, kind: 'dept', name: '信息技术部空间' }]

beforeEach(() => {
  vi.clearAllMocks()
  files.spaces.value = []
  files.spacesStatus.value = 'loading'
  h.load.mockImplementation(async () => {
    files.spaces.value = list
    files.spacesStatus.value = 'ready'
  })
})

async function open(picked: number[]) {
  const w = track(mount(KbRange, { props: { modelValue: picked, total: 4, 'onUpdate:modelValue': (v: number[]) => void w.setProps({ modelValue: v }) }, attachTo: document.body }))
  await flushPromises()
  return w
}
const items = () => [...document.querySelectorAll<HTMLElement>('.rmenu [role^=menuitem]')]
const label = (w: Awaited<ReturnType<typeof open>>) => w.get('.chip').text()

it('默认是全部有权限的空间；能只选几个，再点全部就清掉', async () => {
  const w = await open([])
  expect([label(w), h.load.mock.calls.length]).toEqual(['检索范围：全部有权限的空间（4 个）', 0])
  await w.get('.chip').trigger('click')
  await flushPromises()
  expect(items().map((i) => i.textContent!.trim())).toEqual(['全部有权限的空间', '我的文件', '信息技术部空间'])
  items()[2]!.click()
  await flushPromises()
  expect(label(w)).toBe('检索范围：信息技术部空间')
  items()[1]!.click()
  await flushPromises()
  expect([label(w), items().map((i) => i.getAttribute('aria-checked'))]).toEqual(['检索范围：指定的 2 个空间', ['false', 'true', 'true']])
  items()[0]!.click()
  await flushPromises()
  expect(w.props('modelValue')).toEqual([])
})

it('以前指定的空间：取到名字，已经没有权限的去掉；没取到时不动', async () => {
  expect(label(await open([3, 77]))).toBe('检索范围：信息技术部空间')
  files.spaces.value = []
  h.load.mockImplementation(async () => void (files.spacesStatus.value = 'failed'))
  const w = await open([3, 77])
  expect(label(w)).toBe('检索范围：指定的 2 个空间')
  await w.get('.chip').trigger('click')
  await flushPromises()
  expect(document.querySelector('.rmenu [role=status]')!.textContent!.trim()).toBe('空间没有取到，请重新打开再试')
})
