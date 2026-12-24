import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import type { AIModelOption } from '@im/protocol'
import { toasts } from '../../im/notify'
import { track } from '../../test/support'
import AiComposer from '../AiComposer.vue'

const model = (id: string, more: Partial<AIModelOption> = {}): AIModelOption => ({ model_id: id, name: id, provider: '单位大模型平台', is_public: false, default: false, available: true, ...more })
const main = model('qwen', { default: true })
const outside = model('deepseek', { provider: 'DeepSeek', is_public: true, available: false })

const show = (props: Partial<InstanceType<typeof AiComposer>['$props']> = {}) =>
  track(mount(AiComposer, { props: { modelValue: '问题', sendKey: 'enter', models: [main, outside], current: main, mayUsePublic: false, ...props }, attachTo: document.body }))

describe('AI 助手的输入区', () => {
  it('回车发送、Shift 加回车换行；没写内容不发', async () => {
    const w = show()
    const ta = w.get('textarea')
    await ta.trigger('keydown', { key: 'Enter', shiftKey: true })
    expect(w.emitted('send')).toBeUndefined()
    await ta.trigger('keydown', { key: 'Enter' })
    await w.get('.btn-p').trigger('click')
    expect(w.emitted('send')).toHaveLength(2)
    await w.setProps({ modelValue: '  ' })
    await ta.trigger('keydown', { key: 'Enter' })
    expect(w.emitted('send')).toHaveLength(2)
    expect(w.get('.btn-p').attributes('disabled')).toBeDefined()
  })

  it('选模型：写明默认、第三方、暂不可用', async () => {
    const w = show()
    expect(w.get('.chip').text()).toBe('模型：内网平台 · qwen（默认）')
    await w.get('.chip').trigger('click')
    const items = [...document.querySelectorAll<HTMLElement>('.mmenu .mo')]
    expect(items.map((i) => i.querySelector('small')!.textContent)).toEqual(['默认 · 单位大模型平台', '内容会脱敏后发给第三方模型 · 暂不可用'])
    items[1]!.click()
    expect(w.emitted('pick')).toEqual([['deepseek']])
    expect(w.find('.pub').exists()).toBe(false)
    await w.setProps({ mayUsePublic: true }) // 现在的是内网的，用不了时会改用公网的
    expect(w.get('.pub').text()).toBe('内容会脱敏后发给第三方模型')
  })

  it('最多 5000 字；粘贴的放不下时说明', () => {
    const ta = show({ modelValue: '字'.repeat(4990) }).get('textarea').element
    expect(ta.maxLength).toBe(5000)
    ta.setSelectionRange(0, 5)
    const paste = (n: number) => {
      const e = new Event('paste', { bubbles: true })
      Object.defineProperty(e, 'clipboardData', { value: { getData: () => '长'.repeat(n) } })
      ta.dispatchEvent(e)
      return toasts.value.map((t) => t.text)
    }
    expect(paste(15)).toEqual([])
    expect(paste(16)).toEqual(['最多 5000 字，超出的没有粘贴进来'])
  })

  it('只有默认的一个模型：不给选，写明用的是哪个', () => {
    const w = show({ models: [main] })
    expect([w.find('.chip').exists(), w.get('.tools .help').text()]).toEqual([false, '模型：内网平台 · qwen（管理员配置）'])
  })
})
