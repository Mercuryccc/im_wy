import { beforeEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { presence } from '../../im/presence'
import { track } from '../../test/support'
import ReadList from '../ReadList.vue'

const NAMES: Record<number, string> = { 12: '赵磊', 17: '张伟', 21: '李娜' }

function mountList(read: number[], unread: number[], canRemind = true) {
  return track(mount(ReadList, { props: { read, unread, canRemind, nameOf: (id: number) => NAMES[id], avatarOf: () => undefined } }))
}

/** 名单里的人名，按显示顺序。 */
const names = (w: ReturnType<typeof mountList>, row: string) => w.findAll(row).map((r) => r.findAll('span').at(-1)!.text())

beforeEach(() => presence.clear())

describe('已读名单', () => {
  it('有人没读时先显示未读，切换后显示已读和应读人数', async () => {
    const w = mountList([21], [17, 12])
    expect(w.findAll('.seg button').map((b) => b.text())).toEqual(['已读1', '未读2'])
    expect(names(w, '.ur')).toEqual(['张伟', '赵磊'])

    await w.findAll('.seg button')[0]!.trigger('click')
    expect(names(w, '.rp')).toEqual(['李娜'])
    expect(w.text()).toContain('应读 3 人')
    expect(w.find('.rmd').exists()).toBe(false)
  })

  it('全部读过时先显示已读；未读那边写“所有人都已读”，不能再提醒', async () => {
    const w = mountList([21, 17], [])
    expect(w.findAll('.rp')).toHaveLength(2)
    await w.findAll('.seg button')[1]!.trigger('click')
    expect(w.text()).toContain('所有人都已读')
    expect(w.get('.rmd').attributes('disabled')).toBeDefined()
  })

  it('未读的人带在线状态；通讯录里没有的人写“某同事”', () => {
    presence.set(17, { user_id: 17, status: 'busy', note: '开会' } as never)
    const w = mountList([], [17, 99])
    const rows = w.findAll('.ur')
    expect(rows[0]!.get('small').text()).toBe('忙碌 · 开会')
    expect(rows[0]!.get('small').classes()).toContain('tx-bad')
    expect(rows[1]!.text()).toContain('某同事')
    expect(rows[1]!.get('small').text()).toBe('')
  })

  it('点“单独提醒未读的人”发出 remind；超过 3 天的不能点，并说明原因', async () => {
    const w = mountList([21], [17])
    await w.get('.rmd').trigger('click')
    expect(w.emitted('remind')).toHaveLength(1)

    await w.setProps({ canRemind: false })
    expect(w.get('.rmd').attributes('disabled')).toBeDefined()
    expect(w.get('.rmd').attributes('title')).toContain('3 天')
  })

  it('勾了几个就只提醒这几个；勾的人读过了就不算，都读过了回到提醒全部；超过 3 天不能勾', async () => {
    const w = mountList([], [17, 12, 21])
    const tick = (i: number) => w.findAll('.ur input')[i]!.setValue(true)
    const button = () => w.get('.rmd').text()
    expect(button()).toBe('单独提醒未读的人')
    await tick(0)
    await tick(2)
    expect(button()).toBe('提醒选中的 2 人')
    await w.get('.rmd').trigger('click')
    await w.setProps({ read: [17], unread: [12, 21] })
    expect(button()).toBe('提醒选中的 1 人')
    await w.get('.rmd').trigger('click')
    await w.setProps({ read: [17, 21], unread: [12] })
    expect(button()).toBe('单独提醒未读的人')
    await w.get('.rmd').trigger('click')
    expect(w.emitted('remind')).toEqual([[[17, 21]], [[21]], []])
    await w.setProps({ canRemind: false })
    expect(w.get('.ur input').attributes('disabled')).toBeDefined()
  })

  it('名单开着时有人读了：人从未读移到已读', async () => {
    const w = mountList([21], [17, 12])
    await w.setProps({ read: [21, 17], unread: [12] })
    expect(names(w, '.ur')).toEqual(['赵磊'])
    expect(w.findAll('.seg button').map((b) => b.text())).toEqual(['已读2', '未读1'])
  })
})
