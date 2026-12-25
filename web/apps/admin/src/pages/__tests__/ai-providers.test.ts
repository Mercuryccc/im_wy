/** 模型与路由 · 模型提供方：列表、测试连接、启停和删除。 */
import { ApiError } from '@im/core'
import type { AIProvider, AIProviderUpdateRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ModelsPage from '../ai/ModelsPage.vue'
import { provider, publicProvider } from './ai-data'
import { click, menuItem, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const LIST = '/admin/ai/providers'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const cells = (): string[] => [...document.querySelectorAll('.providers tbody tr')].map((r) => [...r.querySelectorAll('td')].slice(0, 6).map((c) => squash(c.textContent)).join('|'))
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
async function act(name: string, item: string): Promise<void> {
  ;(await menuItem(`${name}的更多操作`, item)).click()
  await settle()
}

let items: AIProvider[]
beforeEach(() => {
  reset()
  items = [provider(), publicProvider()]
  on(`GET ${LIST}`, () => ({ items }))
  for (const id of [1, 3]) on(`PATCH ${LIST}/${id}`, (req: AIProviderUpdateRequest) => ({ ...items.find((p) => p.id === id)!, ...req }))
})

describe('列表', () => {
  it('写明类型、经代理、连不上的原因和状态', async () => {
    const at = new Date()
    at.setHours(0, 5, 0, 0)
    items.push(provider({ id: 4, name: '备用平台', status: 'down', last_error: '返回 503', last_error_at: at.toISOString(), base_url: 'http://bak.example/v1', models: ['m'], max_concurrency: 4 }))
    items.push(provider({ id: 5, name: '旧平台', enabled: false, status: 'disabled' }))
    await open(ModelsPage)
    expect(squash(document.querySelector('.providers h2')!.textContent)).toBe('模型提供方4 个 · 都走 OpenAI 兼容接口')
    expect(cells()).toEqual([
      '单位大模型平台|内网平台|https://llm.example/v1|qwen-72b、qwen-32b|32|正常',
      'DeepSeek|公网|https://public.example/v1经单位出网代理|deepseek-chat|8|公网已关闭',
      '备用平台|内网平台|http://bak.example/v1返回 503 · 今天 00:05|m|4|不可用',
      '旧平台|内网平台|https://llm.example/v1|qwen-72b、qwen-32b|32|已停用',
    ])
  })

  it('没有提供方、没有取到时分别说明', async () => {
    items = []
    await open(ModelsPage)
    expect(pageText()).toContain('还没有模型提供方，AI 功能都不可用')
    on(`GET ${LIST}`, () => {
      throw new ApiError(500, 'internal', '服务器内部错误')
    })
    await open(ModelsPage)
    expect(pageText()).toContain('没有取到模型提供方')
  })
})

describe('测试、启停和删除', () => {
  it('测试连接：成功写明模型和耗时，失败写明原因，期间状态是测试中', async () => {
    let finish!: (v: unknown) => void
    on(`POST ${LIST}/1/test`, () => new Promise((r) => (finish = r)))
    await open(ModelsPage)
    await act('单位大模型平台', '测试连接')
    expect(cells()[0]).toMatch(/测试中$/)
    finish({ ok: true, model: 'qwen-72b', latency_ms: 320 })
    await shows('“单位大模型平台”连接正常：qwen-72b，320 毫秒')
    expect(cells()[0]).toMatch(/正常$/)
    on(`POST ${LIST}/1/test`, () => ({ ok: false, model: 'qwen-72b', latency_ms: 0, err: { code: 'unavailable', msg: '返回 401（invalid_api_key）' } }))
    await act('单位大模型平台', '测试连接')
    await shows('连接失败：返回 401（invalid_api_key）')
    on(`POST ${LIST}/3/test`, () => {
      throw new ApiError(409, 'ai_public_disabled', '公网大模型没有开启，不能测试')
    })
    await act('DeepSeek', '测试连接')
    await shows('公网大模型没有开启，不能测试')
    expect(cells()[1]).toMatch(/公网已关闭$/)
  })

  it('启用公网的要确认，启用内网的不用', async () => {
    items = [provider({ enabled: false, status: 'disabled' }), publicProvider({ enabled: false, status: 'disabled' })]
    await open(ModelsPage)
    await act('DeepSeek', '启用')
    expect(box()).toContain('启用公网提供方“DeepSeek”？')
    await click('.el-message-box button', '取消')
    expect(sent(`PATCH ${LIST}/3`)).toHaveLength(0)
    await act('单位大模型平台', '启用')
    expect(sent(`PATCH ${LIST}/1`)).toEqual([{ enabled: true }])
    await shows('“单位大模型平台”已启用')
  })

  it('删除要确认；还在用的说明先换掉；已经被别人删掉的说一声', async () => {
    on(`DELETE ${LIST}/1`, () => {
      throw new ApiError(409, 'ai_provider_in_use', '还在使用', { features: ['summary'] })
    })
    on(`DELETE ${LIST}/3`, () => undefined)
    await open(ModelsPage)
    await act('单位大模型平台', '删除')
    await click('.el-message-box button', '删除')
    await shows('“单位大模型平台”还在给“会话总结”用，先在“能力路由”里换掉')
    await act('DeepSeek', '删除')
    await click('.el-message-box button', '删除')
    expect(cells()).toHaveLength(1)
    items = []
    await act('单位大模型平台', '停用')
    await shows('这个提供方已经被别人删除')
    expect(cells()).toEqual([])
  })
})
