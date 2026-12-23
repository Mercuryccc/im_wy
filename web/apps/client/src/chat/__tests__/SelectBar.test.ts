import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { track } from '../../test/support'
import MessageRow from '../MessageRow.vue'
import SelectBar from '../SelectBar.vue'
import type { MessageVM } from '../rows'

const vm = (over: Partial<MessageVM> = {}) =>
  ({
    kind: 'message', key: 'm1', seq: 12, mine: false, senderId: 21, senderKind: 'user', senderName: '李娜', roleTag: '', tag: '', time: '10:20',
    text: '你好', segments: [{ type: 'text', text: '你好' }], summary: '', canQuote: true, canRecall: false, forward: 'any', createdAt: 0, ...over,
  }) as MessageVM

const mountRow = (props: object) =>
  track(mount(MessageRow, { props: { vm: vm(), avatarOf: () => undefined, nameOf: () => undefined, highlight: false, now: 0, ...props }, attachTo: document.body }))

async function menuOf(wrapper: ReturnType<typeof mountRow>): Promise<HTMLElement[]> {
  await wrapper.get('button[aria-label="消息操作"]').trigger('click')
  const items = Array.from(document.querySelectorAll<HTMLElement>('.im-pop [role="menuitem"]'))
  return items
}

describe('多选', () => {
  it('菜单里的“转发”“多选”；发送中、失败的消息没有这两项', async () => {
    const w = mountRow({})
    const items = await menuOf(w)
    items.find((b) => b.textContent?.trim() === '转发')!.click()
    items.find((b) => b.textContent?.trim() === '多选')!.click()
    expect(w.emitted('forward')?.[0]?.[0]).toMatchObject({ key: 'm1' })
    expect(w.emitted('select')?.[0]?.[0]).toMatchObject({ key: 'm1' })
    await flushPromises()

    const texts = (await menuOf(mountRow({ vm: vm({ mine: true, state: 'sending', forward: 'none' }) }))).map((b) => b.textContent?.trim())
    expect(texts).not.toContain('转发')
    expect(texts).not.toContain('多选')
  })

  it('多选时每行有勾选框；没选上（满 100 条）时不留勾；不能转发的勾不了', async () => {
    const w = mountRow({ selecting: true, selected: false })
    const box = w.get('input[type="checkbox"]')
    await box.setValue(true)
    expect(w.emitted('toggle')).toHaveLength(1)
    await flushPromises()
    expect((box.element as HTMLInputElement).checked).toBe(false)
    await w.setProps({ selected: true })
    expect((box.element as HTMLInputElement).checked).toBe(true)
    await w.setProps({ vm: vm({ forward: 'none' }), selected: false })
    expect(box.attributes('disabled')).toBeDefined()
    await w.setProps({ vm: { kind: 'system', key: 's', text: '李娜撤回了一条消息', canReedit: false, originalText: '' } })
    expect(w.find('input[type="checkbox"]').exists()).toBe(false)
  })

  it('操作条：条数；有应用消息时不能逐条转发；一条没选时都不能点', async () => {
    const w = track(mount(SelectBar, { props: { count: 3, mergedOnly: 0 } }))
    const [each, merged, cancel] = w.findAll('button')
    expect(w.get('[role="status"]').text()).toContain('已选 3 条')
    await each!.trigger('click')
    await merged!.trigger('click')
    await cancel!.trigger('click')
    expect(Object.keys(w.emitted())).toEqual(expect.arrayContaining(['each', 'merged', 'cancel']))
    await w.setProps({ mergedOnly: 1 })
    expect(w.text()).toContain('有 1 条应用消息，只能合并转发')
    expect(each!.attributes('disabled')).toBeDefined()
    expect(merged!.attributes('disabled')).toBeUndefined()
    await w.setProps({ count: 0, mergedOnly: 0 })
    expect(merged!.attributes('disabled')).toBeDefined()
  })
})
