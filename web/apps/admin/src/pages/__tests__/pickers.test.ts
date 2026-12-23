import type { UserRef } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import MemberPicker from '../org/MemberPicker.vue'
import PeoplePicker from '../org/PeoplePicker.vue'
import { byText, choose, click, fill, open, point, press, reset, settle, user } from './fake'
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
})
