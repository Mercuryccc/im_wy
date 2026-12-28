import { describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { OrgBook } from '@im/core'
import type { OrgContact, OrgSyncResponse } from '@im/protocol'
import MemberPicker from '../MemberPicker.vue'
import { contact, track } from '../../test/support'

// tygo 把可空的 parent_id 生成为可选 number，服务端对顶级部门实际输出 null
const ROOT = null as unknown as number

const FULL: OrgSyncResponse = {
  mode: 'full',
  version: 'o_12873_5f2a',
  depts: [
    { id: 1, parent_id: ROOT, name: '本单位', sort: 0, group_conv_id: 3001 },
    { id: 3, parent_id: 1, name: '信息技术部', sort: 2, leader_ids: [12, 21], group_conv_id: 3003 },
    { id: 32, parent_id: 3, name: '运维组', sort: 2 },
  ],
  users: [
    contact({ id: 9, display_name: '王强', pinyin: 'wangqiang', depts: [{ dept_id: 32, title: '系统管理员', primary: true, sort: 1 }] }),
    contact({ id: 21, display_name: '李娜', pinyin: 'lina', depts: [{ dept_id: 3, title: '部门副主任', primary: true, sort: 2 }] }),
    contact({ id: 12, display_name: '赵磊', pinyin: 'zhaolei', pinyin_initials: 'zl', depts: [{ dept_id: 3, title: '部门主任', primary: true, sort: 1 }] }),
    contact({ id: 19, display_name: '吴昊', pinyin: 'wuhao', depts: [{ dept_id: 32, title: '运维工程师', primary: true, sort: 9 }], disabled: true }),
    contact({ id: 40, display_name: '同群的人', depts: undefined, limited: true }),
  ],
  removed_dept_ids: [],
  removed_user_ids: [],
}

interface PickerProps {
  modelValue: number[]
  mode: 'create' | 'add'
  meId: number
  book: OrgBook
  avatarOf: (userId: number) => number | undefined
  recentIds: number[]
  groups: Array<{ id: number; name: string }>
  groupContacts: OrgContact[] | undefined
  groupLoading: boolean
  exclude: number[]
}

function makeBook(): OrgBook {
  const book = new OrgBook()
  book.apply(FULL)
  book.setMe(book.user(9))
  return book
}

function mountPicker(props: Partial<PickerProps> = {}) {
  const wrapper = track(
    mount(MemberPicker, {
      props: {
        modelValue: [],
        mode: 'create',
        meId: 9,
        book: makeBook(),
        avatarOf: () => undefined,
        recentIds: [],
        groups: [],
        groupContacts: undefined,
        groupLoading: false,
        exclude: [],
        ...props,
        'onUpdate:modelValue': (value: number[]) => void wrapper.setProps({ modelValue: value }),
      },
      attachTo: document.body,
    }),
  )
  return wrapper
}

function rowNames(wrapper: ReturnType<typeof mountPicker>): string[] {
  return wrapper.findAll('.pkl button.pk').map((row) => row.get('.pn').text())
}

/** 名字所在的行；找不到直接报错（测试里的行都应当存在）。 */
function row(wrapper: ReturnType<typeof mountPicker>, name: string) {
  const found = wrapper.findAll('.pkl button.pk').find((r) => r.text().includes(name))
  if (!found) throw new Error(`列表里没有 ${name}`)
  return found
}

/** 左侧“也可以从”里的一个来源按钮（群按钮带 title，部门树里可能有同名节点）。 */
function source(wrapper: ReturnType<typeof mountPicker>, title: string) {
  const found = wrapper.findAll('.gcl button.org').find((b) => b.attributes('title') === title || b.text().trim() === title)
  if (!found) throw new Error(`左侧没有 ${title}`)
  return found
}

function updates(wrapper: ReturnType<typeof mountPicker>): number[][] {
  return (wrapper.emitted('update:modelValue') ?? []).map((event) => event[0] as number[])
}

describe('选人', () => {
  it('发起群聊：本人在最上面、已勾选且不能取消，列表里不再重复；点一行勾选、再点取消', async () => {
    const wrapper = mountPicker()
    const self = wrapper.get('.pkl .self')
    expect(self.text()).toContain('王强（我）')
    expect(self.text()).toContain('建群后是群主')
    expect(self.attributes('aria-disabled')).toBe('true')
    // 部门直属的在前，再按排序
    expect(rowNames(wrapper)).toEqual(['赵磊', '李娜'])

    await row(wrapper, '李娜').trigger('click')
    await flushPromises()
    expect(updates(wrapper)).toEqual([[21]])
    expect(row(wrapper, '李娜').attributes('aria-checked')).toBe('true')
    expect(wrapper.get('.gcr .gch').text()).toContain('2 人')
    expect(wrapper.get('.chl').text()).toContain('李娜')

    await row(wrapper, '李娜').trigger('click')
    await flushPromises()
    expect(updates(wrapper)).toEqual([[21], []])
  })

  it('给已有的群添加成员：已在群里的人显示“已在群内”，不能选', async () => {
    const wrapper = mountPicker({ mode: 'add', exclude: [21] })
    expect(wrapper.find('.pkl .self').exists()).toBe(false)
    const lina = row(wrapper, '李娜')
    expect(lina.text()).toContain('已在群内')
    expect(lina.attributes('aria-disabled')).toBe('true')
    await lina.trigger('click')
    expect(updates(wrapper)).toHaveLength(0)
    await row(wrapper, '赵磊').trigger('click')
    expect(updates(wrapper)).toEqual([[12]])
  })

  it('群人数上限由后台设置：已经选了 500 人、群里已有 500 人时照样能选，由服务端判断', async () => {
    const many = Array.from({ length: 500 }, (_, i) => 1000 + i)
    for (const props of [{ modelValue: many }, { mode: 'add', exclude: many }] as const) {
      const wrapper = mountPicker(props as never)
      expect(wrapper.get('.gcr .gch').text()).not.toContain('上限')
      await row(wrapper, '李娜').trigger('click')
      expect(updates(wrapper).at(-1)).toContain(21)
      wrapper.unmount()
    }
  })

  it('搜索按姓名、拼音匹配；停用的和看不到的人不出现', async () => {
    const wrapper = mountPicker()
    await wrapper.get('.gcl input[type="search"]').setValue('zl')
    expect(rowNames(wrapper)).toEqual(['赵磊'])
    expect(wrapper.find('.pkl .self').exists()).toBe(false)
    await wrapper.get('.gcl input[type="search"]').setValue('吴')
    expect(rowNames(wrapper)).toEqual([])
    expect(wrapper.get('.pkl .pk-note').text()).toContain('没有匹配的人')
  })

  it('可以从最近联系人和我的群成员里选人；选群时抛出 loadGroup', async () => {
    const book = makeBook()
    const wrapper = mountPicker({ book, recentIds: [21, 40, 12], groups: [{ id: 3003, name: '信息技术部' }] })
    await source(wrapper, '最近联系人').trigger('click')
    expect(rowNames(wrapper)).toEqual(['李娜', '赵磊'])
    expect([wrapper.get('.gcm .gch b').text(), wrapper.get('.pkl').attributes('aria-label')]).toEqual(['最近联系人', '最近联系人列表'])

    // 群收在“我的群组”里，点开才列出来；群按钮带 title（左侧部门树里也有同名节点）
    expect(wrapper.find('.gcl button[title]').exists()).toBe(false)
    await source(wrapper, '我的群组').trigger('click')
    await source(wrapper, '信息技术部').trigger('click')
    expect(wrapper.emitted('loadGroup')?.[0]).toEqual([3003])
    expect(wrapper.get('.gcm .gch').text()).toContain('信息技术部')
    // 容器取回群成员后传进来，列表换成这个群的人
    await wrapper.setProps({ groupContacts: [book.user(12)!, book.user(19)!] })
    expect(rowNames(wrapper)).toEqual(['赵磊'])
  })

  it('标题的人数算上本人，和左侧部门的人数一致；本人不在的部门、最近联系人不算', async () => {
    const wrapper = mountPicker({ recentIds: [21] })
    const count = () => wrapper.get('.gcm .gch .num').text()
    expect(count()).toBe('3 人')
    await source(wrapper, '最近联系人').trigger('click')
    expect(count()).toBe('1 人')
    expect(mountPicker({ mode: 'add' }).get('.gcm .gch .num').text()).toBe('3 人')
  })

  it('没有群、没有最近联系人：不给点进去是空的入口', () => {
    expect(mountPicker().text()).not.toContain('也可以从')
    const some = mountPicker({ groups: [{ id: 3003, name: '甲群' }] }).text()
    expect([some.includes('我的群组'), some.includes('最近联系人')]).toEqual([true, false])
  })
})
