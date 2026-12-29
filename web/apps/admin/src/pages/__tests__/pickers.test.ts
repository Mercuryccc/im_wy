import type { UserRef } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import DeptPicker from '../org/DeptPicker.vue'
import GroupPicker from '../open/GroupPicker.vue'
import MemberPicker from '../org/MemberPicker.vue'
import PeoplePicker from '../org/PeoplePicker.vue'
import { useDepts } from '../org/useDepts'
import { DEPTS, byText, choose, click, fill, open, point, press, reset, settle, user } from './fake'
import { on } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const names = ['张伟', '张三', '张四', '张五']
const shown = (): string[] => [...document.querySelectorAll('.el-select__tags-text')].map((e) => e.textContent!.trim())
/** 高亮的候选人。 */
const lit = (): string => document.querySelector('.el-select-dropdown__item.is-hovering')?.textContent?.trim() ?? ''

describe('选人框：只选进点过的人', () => {
  beforeEach(() => {
    reset()
    on('GET /admin/user-search', () => ({ items: names.map((n, i) => ({ user: { id: i + 1, display_name: n }, username: `IT000${i + 1}`, state: 'active', depts: [] })) }))
    on('GET /admin/users', () => ({ items: names.map((n, i) => user({ id: i + 1, display_name: n, username: `IT000${i + 1}` })), total: 4 }))
  })

  it('按姓名检索的：选中后没有高亮，再按回车、改关键词马上按回车都不多选', async () => {
    const picked = ref<UserRef[]>([])
    await open(defineComponent(() => () => h(PeoplePicker, { label: '人员', modelValue: picked.value, 'onUpdate:modelValue': (v: UserRef[]) => (picked.value = v) })))
    await choose('人员', '张', '张伟')
    expect(lit()).toBe('')
    await press('人员', 'Enter')
    expect(shown()).toEqual(['张伟'])
    // 方向键按列出的顺序走，选中的就是高亮的
    await fill('人员', '张')
    await vi.waitFor(() => byText('.el-select-dropdown__item', '张三IT0002'))
    await press('人员', 'ArrowDown')
    expect(lit()).toContain('张三')
    // 高亮着一个人时改了关键词，新的结果还没回来
    const input = byText('input', '人员') as HTMLInputElement
    input.value = '李娜'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await press('人员', 'Enter')
    expect(shown()).toEqual(['张伟'])
  })

  it('只选一个、包括离职的：再选一个就换掉，能清空，已禁用的写明', async () => {
    on('GET /admin/user-search', () => ({ items: names.map((n, i) => ({ user: { id: i + 1, display_name: n }, username: `IT000${i + 1}`, state: i ? 'active' : 'disabled', depts: [{ id: 3, name: '信息技术部' }] })) }))
    const picked = ref<UserRef[]>([])
    await open(defineComponent(() => () => h(PeoplePicker, { label: '账号', single: true, everyone: true, modelValue: picked.value, 'onUpdate:modelValue': (v: UserRef[]) => (picked.value = v) })))
    await fill('账号', '张')
    await vi.waitFor(() => byText('.el-select-dropdown__item', '张伟IT0001 · 信息技术部 · 已禁用'))
    await choose('账号', '张', '张伟')
    expect(picked.value).toEqual([{ id: 1, display_name: '张伟' }])
    await choose('账号', '张', '张三')
    expect(picked.value).toEqual([{ id: 2, display_name: '张三' }])
    expect(document.querySelector('.el-select__placeholder')!.textContent).toContain('张三')
    byText('input', '账号').closest('.el-select')!.dispatchEvent(new MouseEvent('mouseenter'))
    await settle()
    document.querySelector<HTMLElement>('.el-select__clear')!.click()
    await settle()
    expect(picked.value).toEqual([])
  })

  it('选部门直属人员的：选中后再按回车不多选，接着点别人可以', async () => {
    const ids = ref<number[]>([])
    await open(defineComponent(() => () => h(MemberPicker, { deptId: 3, picked: [], placeholder: '领导', modelValue: ids.value, 'onUpdate:modelValue': (v: number[]) => (ids.value = v) })))
    byText('input', '领导').closest<HTMLElement>('.el-select__wrapper')!.click()
    await settle()
    point(byText('.el-select-dropdown__item', '张三（IT0002）'))
    await click('.el-select-dropdown__item', '张三（IT0002）')
    expect(lit()).toBe('')
    await press('领导', 'Enter')
    expect(ids.value).toEqual([2])
    await press('领导', 'ArrowDown')
    await press('领导', 'Enter')
    await press('领导', 'Enter')
    expect(ids.value).toEqual([2, 1])
  })

  it.each([
    ['人员', 'GET /admin/user-search', '张', () => h(PeoplePicker, { label: '人员', modelValue: [] })],
    ['领导', 'GET /admin/users', '张', () => h(MemberPicker, { deptId: 3, picked: [], placeholder: '领导', modelValue: [] })],
    ['可以发消息的群', 'GET /admin/apps/group-options', '群', () => h(GroupPicker, { label: '可以发消息的群', modelValue: [] })],
  ])('%s：关键词超过 100 字的不检索，写明最多多少字；删短了照常检索', async (label, api, word, view) => {
    const asked: string[] = []
    on(api, (query: { q?: string }) => (asked.push(query.q ?? ''), { items: [], total: 0 }))
    await open(defineComponent(() => view))
    asked.length = 0
    await fill(label, word.repeat(101))
    await vi.waitFor(() => byText('.el-select-dropdown__empty', '最多 100 字'))
    expect(asked).toEqual([])
    await fill(label, ` ${word.repeat(100)} `)
    await vi.waitFor(() => expect(asked).toEqual([word.repeat(100)]))
    expect(document.querySelector('.el-select-dropdown__empty')?.textContent ?? '').not.toContain('最多')
  })

  it('选多个部门的：打开、筛选、选中以后按回车都不会去掉已选的；方向键高亮了哪个就选哪个', async () => {
    on('GET /admin/depts', () => ({ items: DEPTS }))
    const ids = ref<number[]>([32, 3])
    await open(defineComponent(() => {
      const store = useDepts()
      void store.load()
      return () => h(DeptPicker<number[]>, { store, multiple: true, exclude: [1], label: '部门', modelValue: ids.value, 'onUpdate:modelValue': (v: number[]) => (ids.value = v) })
    }))
    await press('部门', 'Enter')
    await press('部门', 'Enter')
    expect(ids.value).toEqual([32, 3])
    await fill('部门', '综合')
    expect(lit()).toBe('')
    await press('部门', 'Enter')
    expect(ids.value).toEqual([32, 3])
    // 用输入法打的：上屏以后组件才筛选、放高亮
    const input = byText('input', '部门') as HTMLInputElement
    input.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
    input.value = '网络'
    input.dispatchEvent(new CompositionEvent('compositionupdate', { data: '网络', bubbles: true }))
    input.dispatchEvent(new InputEvent('input', { isComposing: true, bubbles: true }))
    await settle()
    input.dispatchEvent(new CompositionEvent('compositionend', { data: '网络', bubbles: true }))
    await settle()
    expect(lit()).toBe('')
    await press('部门', 'Enter')
    expect(ids.value).toEqual([32, 3])
    await fill('部门', '综合')
    await press('部门', 'ArrowDown')
    expect(lit()).toBe('综合办公室')
    await press('部门', 'Enter')
    expect(ids.value).toEqual([32, 3, 4])
    await press('部门', 'Enter')
    expect(ids.value).toEqual([32, 3, 4])
    // 真的浏览器里，按方向键以后焦点在部门树里
    const node = document.querySelector<HTMLElement>('.el-tree-node[data-key="33"]')!
    node.dispatchEvent(new KeyboardEvent('keydown', { code: 'Enter', key: 'Enter', bubbles: true }))
    await settle()
    expect(ids.value).toEqual([32, 3, 4, 33])
  })
})
