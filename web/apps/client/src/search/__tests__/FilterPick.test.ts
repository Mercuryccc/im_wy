import { describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import FilterPick, { type PickOption } from '../FilterPick.vue'
import { track } from '../../test/support'

const options: PickOption[] = [
  { id: 1024, label: '信息技术部', hint: '38 人' },
  { id: 1030, label: '项目周会', hint: '12 人' },
  { id: 2048, label: '李娜' },
]

function mountPick(props: Partial<InstanceType<typeof FilterPick>['$props']> = {}) {
  return track(
    mount(FilterPick, {
      props: { label: '会话', allText: '全部会话', source: (query: string) => options.filter((o) => o.label.includes(query.trim())), ...props },
      attachTo: document.body,
    }),
  )
}

function optionLabels(): Array<string | undefined> {
  return [...document.body.querySelectorAll('[role="option"]')].map((el) => el.querySelector('span')?.textContent?.trim())
}

async function openPanel(wrapper: ReturnType<typeof mountPick>): Promise<HTMLElement> {
  await wrapper.find('button.ipt').trigger('click')
  await flushPromises()
  return document.body.querySelector<HTMLElement>('.fp-panel')!
}

function key(el: Element, key: string): void {
  el.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }))
}

describe('筛选用的可查找下拉', () => {
  it('外框显示选中的名字，没选时显示“全部”', async () => {
    const wrapper = mountPick()
    expect(wrapper.find('button.ipt').text()).toBe('全部会话')
    expect(wrapper.find('button.ipt').attributes('aria-expanded')).toBe('false')
    await wrapper.setProps({ modelValue: 1030 })
    expect(wrapper.find('button.ipt').text()).toBe('项目周会')
    // 选中的不在选项里：不能写成“全部”
    await wrapper.setProps({ modelValue: 5555, selectedText: '安静的群' })
    expect(wrapper.find('button.ipt').text()).toBe('安静的群')
  })

  it('点开是选项列表，第一项是“全部”；选一项就抛出 ID 并关掉', async () => {
    const wrapper = mountPick()
    const panel = await openPanel(wrapper)
    expect(optionLabels()).toEqual(['全部会话', '信息技术部', '项目周会', '李娜'])
    expect(panel.querySelector('[role="option"]')?.getAttribute('aria-selected')).toBe('true')
    expect(wrapper.find('button.ipt').attributes('aria-expanded')).toBe('true')

    const target = [...panel.querySelectorAll<HTMLElement>('[role="option"]')][1]!
    target.click()
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toEqual([[1024]])
    expect(document.body.querySelector('.fp-panel')).toBeNull()
    // 选完焦点回到外框按钮上
    expect(document.activeElement).toBe(wrapper.find('button.ipt').element)
  })

  it('选项里的“全部”抛出 undefined', async () => {
    const wrapper = mountPick({ modelValue: 1024 })
    const panel = await openPanel(wrapper)
    panel.querySelector<HTMLElement>('[role="option"]')!.click()
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toEqual([[undefined]])
  })

  it('不带搜索框：↑ ↓ 在选项之间移动焦点', async () => {
    const wrapper = mountPick()
    const panel = await openPanel(wrapper)
    const items = [...panel.querySelectorAll<HTMLElement>('[role="option"]')]
    expect(document.activeElement).toBe(items[0])
    key(items[0]!, 'ArrowDown')
    expect(document.activeElement).toBe(items[1])
    key(items[1]!, 'ArrowDown')
    expect(document.activeElement).toBe(items[2])
    key(items[2]!, 'ArrowUp')
    key(items[1]!, 'ArrowUp')
    key(items[0]!, 'ArrowUp')
    expect(document.activeElement).toBe(items[0])
  })

  it('带搜索框：输入的词交给 source，焦点留在输入框里，Enter 定停在的那一项', async () => {
    const source = vi.fn((query: string) => options.filter((o) => o.label.includes(query.trim())))
    const wrapper = mountPick({ label: '发送人', allText: '全部', source, searchable: true, searchPlaceholder: '输入姓名、拼音或工号' })
    const panel = await openPanel(wrapper)
    const input = panel.querySelector<HTMLInputElement>('input')!
    expect(document.activeElement).toBe(input)
    expect(source).toHaveBeenLastCalledWith('')

    input.value = '项目'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()
    expect(source).toHaveBeenLastCalledWith('项目')
    expect(optionLabels()).toEqual(['全部', '项目周会'])
    expect(document.activeElement).toBe(input)

    key(input, 'ArrowDown')
    await nextTick()
    expect(input.getAttribute('aria-activedescendant')).toMatch(/-1030$/)
    key(input, 'Enter')
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')).toEqual([[1030]])
    expect(document.body.querySelector('.fp-panel')).toBeNull()
  })

  it('带搜索框、没有可选项时给出提示；Esc 关掉并把焦点交还', async () => {
    const wrapper = mountPick({
      label: '发送人',
      allText: '全部',
      source: () => [],
      searchable: true,
      emptyHint: '输入姓名、拼音或工号查找',
    })
    const panel = await openPanel(wrapper)
    expect(panel.querySelector('.fp-hint')?.textContent?.trim()).toBe('输入姓名、拼音或工号查找')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(document.body.querySelector('.fp-panel')).toBeNull()
    expect(document.activeElement).toBe(wrapper.find('button.ipt').element)
  })

  it('禁用时点不开', async () => {
    const wrapper = mountPick({ disabled: true })
    await wrapper.find('button.ipt').trigger('click')
    await flushPromises()
    expect(document.body.querySelector('.fp-panel')).toBeNull()
  })
})
