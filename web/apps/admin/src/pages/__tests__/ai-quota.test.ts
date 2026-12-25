/** 模型与路由 · 配额卡片：每人每日 token 上限、超出并发时怎么办、带多少轮上下文。 */
import { ApiError } from '@im/core'
import type { AISettings, AISettingsUpdateRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ModelsPage from '../ai/ModelsPage.vue'
import QuotaCard from '../ai/QuotaCard.vue'
import { FOUR, onPublic, provider, publicProvider, route, settings } from './ai-data'
import { DEPTS, byText, click, fill, open, pageText, reset, settle, shows, visible } from './fake'
import { calls, on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const GET = 'GET /admin/ai/settings'
const PUT = 'PUT /admin/ai/settings'
const LIMIT = '每人每日 token 上限'
const quota = (): string => (document.querySelector('.quota')?.textContent ?? '').replace(/\s+/g, ' ').trim()
const input = (): HTMLInputElement => byText('input', LIMIT) as HTMLInputElement
const save = (): HTMLButtonElement => byText('.quota button', '保存') as HTMLButtonElement
async function pick(label: string, option: string): Promise<void> {
  byText('input', label).closest<HTMLElement>('.el-select__wrapper')!.click()
  await settle()
  await click('.el-select-dropdown__item', option)
}
/** 选中的那一项写的什么。 */
const chosen = (label: string): string => byText('input', label).closest('.el-select__wrapper')!.textContent!.trim()

let now: AISettings
beforeEach(() => {
  reset()
  onPublic()
  now = settings({ proxy_url: 'http://proxy.example.local:3128' })
  on(GET, () => now)
  on(PUT, (req: AISettingsUpdateRequest) => (now = { ...now, ...req }))
})

describe('配额', () => {
  it('三项都写明现在是什么，没有改时不能保存；改了一起提交，出网代理照原来的带上', async () => {
    await open(QuotaCard)
    expect(quota()).toContain('上限用完后，当天不能再用 AI')
    expect([input().value, chosen('超出并发时'), chosen('会话上下文保留'), save().disabled]).toEqual(['200000', '排队，并在界面显示排队位置', '最近 20 轮，更早的先摘要', true])
    await fill(LIMIT, '300000')
    expect([quota().includes('保存后马上生效'), quota().includes('备选也满了')]).toEqual([false, false])
    await pick('超出并发时', '切换到备选模型')
    expect(quota()).toContain('备选也满了时仍然排队')
    await pick('会话上下文保留', '最近 10 轮，更早的先摘要')
    await click('.quota button', '保存')
    expect(sent(PUT)).toEqual([{ daily_token_limit: 300000, on_overload: 'fallback', context_rounds: 10, proxy_url: 'http://proxy.example.local:3128' }])
    await shows('配额已保存')
    expect(save().disabled).toBe(true)
  })

  it('调低上限时提醒今天就生效；改回来就不提醒、不能保存', async () => {
    await open(QuotaCard)
    expect(quota()).toContain('提问和回答都算，每天 0 点清零')
    await fill(LIMIT, '1000')
    expect(quota()).toContain('保存后马上生效，今天已经用到新上限的人明天 0 点才能再用')
    expect(save().disabled).toBe(false)
    await fill(LIMIT, '200000')
    expect([quota().includes('保存后马上生效'), save().disabled]).toEqual([false, true])
  })

  it('清空以后不能保存，离开输入框时还原，不会变成 1；填 0 的改成 1，提醒马上生效', async () => {
    await open(QuotaCard)
    input().value = ''
    input().dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    expect([save().disabled, quota().includes('保存后马上生效')]).toEqual([true, false])
    // 按下“保存”时输入框先失去焦点
    for (const type of ['change', 'blur']) input().dispatchEvent(new Event(type, { bubbles: true }))
    await click('.quota button', '保存')
    expect([input().value, save().disabled, sent(PUT)]).toEqual(['200000', true, []])

    // 改了别的，也不能带着空的上限一起提交
    await pick('会话上下文保留', '最近 10 轮，更早的先摘要')
    input().value = ''
    input().dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    expect(save().disabled).toBe(true)
    await fill(LIMIT, '9000000')
    expect(input().value).toBe('9000000')
    await fill(LIMIT, '0')
    expect([input().value, quota()]).toEqual(['1', expect.stringContaining('保存后马上生效')])
  })

  it('没有取到时可以重新加载', async () => {
    on(GET, () => {
      throw new ApiError(503, 'unavailable', '服务暂时不可用')
    })
    await open(QuotaCard)
    await shows('服务暂时不可用')
    expect([quota(), document.querySelectorAll('.quota button').length]).toEqual([expect.stringContaining('配额没有取到'), 1])
    on(GET, () => now)
    await click('.quota button', '重新加载')
    expect(input().value).toBe('200000')
  })

  it('别人改了另一项：一起留着；改了同一项：换成最新的，说明以后再改', async () => {
    await open(QuotaCard)
    await fill(LIMIT, '300000')
    now = { ...now, context_rounds: 10, proxy_url: '' }
    await click('.quota button', '保存')
    expect(sent(PUT)).toEqual([{ daily_token_limit: 300000, on_overload: 'queue', context_rounds: 10, proxy_url: '' }])
    expect(chosen('会话上下文保留')).toBe('最近 10 轮，更早的先摘要')

    await fill(LIMIT, '400000')
    await pick('超出并发时', '切换到备选模型')
    now = { ...now, daily_token_limit: 500000 }
    await click('.quota button', '保存')
    expect(sent(PUT)).toHaveLength(1)
    await shows('配额刚被别人改过：“每人每日 token 上限”已换成最新的，你在这一项的修改没有保留；其他修改还在，请核对后再保存')
    expect([input().value, chosen('超出并发时')]).toEqual(['500000', '切换到备选模型'])
    await click('.quota button', '保存')
    expect(sent(PUT).at(-1)).toEqual({ daily_token_limit: 500000, on_overload: 'fallback', context_rounds: 10, proxy_url: '' })
  })

  it.each([['504', new ApiError(504, 'unknown', '请求失败（504）')], ['断网', new TypeError('Failed to fetch')]])('没有收到保存的结果（%s）时重新取：已经存好的算保存成功，改回原来的数还能再保存', async (_, error) => {
    on(PUT, (req: AISettingsUpdateRequest) => {
      now = { ...now, ...req }
      throw error
    })
    await open(QuotaCard)
    await fill(LIMIT, '1000')
    await click('.quota button', '保存')
    await shows('配额已保存')
    expect([input().value, save().disabled]).toEqual(['1000', true])
    await fill(LIMIT, '200000')
    await click('.quota button', '保存')
    expect([now.daily_token_limit, pageText().includes('刚被别人改过')]).toEqual([200000, false])
  })

  it('没有收到结果、也没有存成的：修改还在，可以再保存；再取也取不到时要重新加载', async () => {
    let lost = (): unknown => undefined
    on(PUT, () => {
      lost()
      throw new ApiError(502, 'unknown', '请求失败（502）')
    })
    await open(QuotaCard)
    await fill(LIMIT, '1000')
    await click('.quota button', '保存')
    await shows('没有保存成功，你的修改还在，请再保存一次')
    expect([input().value, save().disabled, pageText().includes('配额已保存')]).toEqual(['1000', false, false])

    // 别人正好也改了同一项：换成最新的
    lost = () => (now = { ...now, daily_token_limit: 5000 })
    await click('.quota button', '保存')
    await shows('“每人每日 token 上限”已换成最新的')
    expect([input().value, save().disabled]).toEqual(['5000', true])
    await fill(LIMIT, '1000')

    lost = () => on(GET, () => {
      throw new TypeError('Failed to fetch')
    })
    await click('.quota button', '保存')
    await shows('没有收到结果，配额可能已经保存，请重新加载后核对')
    expect(quota()).toContain('配额没有取到')
    now = { ...now, daily_token_limit: 1000 }
    on(GET, () => now)
    await click('.quota button', '重新加载')
    expect([input().value, save().disabled]).toEqual(['1000', true])
  })

  it('别人刚改成一样的，不用再提交', async () => {
    await open(QuotaCard)
    await pick('会话上下文保留', '最近 10 轮，更早的先摘要')
    now = { ...now, context_rounds: 10 }
    await click('.quota button', '保存')
    await shows('配额已保存')
    expect([sent(PUT), save().disabled]).toEqual([[], true])
  })

  it('保存时不能再改，双击的第二下不算；没有存成的，改的还在', async () => {
    let fail = (): void => undefined
    on(PUT, () => new Promise((_, no) => (fail = () => no(new ApiError(400, 'invalid_request', '请求参数不对', { fields: { daily_token_limit: 'out_of_range' } })))))
    await open(QuotaCard)
    await fill(LIMIT, '300000')
    save().click()
    save().click()
    await settle()
    expect([sent(PUT).length, calls.filter((c) => c.method === 'GET').length, document.querySelector('.quota dl')!.hasAttribute('inert')]).toEqual([1, 2, true])
    fail()
    await shows('每人每日 token 上限要大于 0')
    expect([input().value, save().disabled, document.querySelector('.quota dl')!.hasAttribute('inert')]).toEqual(['300000', false, false])
  })
})

describe('和公网大模型在同一页', () => {
  const card = (): string => (document.querySelector('.public')!.textContent ?? '').replace(/\s+/g, ' ')
  beforeEach(() => {
    on('GET /admin/ai/routes', () => ({ items: FOUR.map((f) => route(f)) }))
    on('GET /admin/ai/providers', () => ({ items: [provider(), publicProvider({ status: now.public.enabled ? 'ok' : 'public_off' })] }))
    on('GET /admin/depts', () => ({ items: DEPTS }))
  })

  it('保存配额时发现代理、总开关刚被别人改过，公网卡片、提供方也跟着变；没有提交的也一样', async () => {
    const providers = (): string => document.querySelector('.providers')!.textContent!
    await open(ModelsPage)
    await fill(LIMIT, '300000')
    now = { ...now, proxy_url: 'http://new.example.local:3128' }
    await click('.quota button', '保存')
    await shows('配额已保存')
    expect([card(), providers()]).toEqual([expect.stringContaining('http://new.example.local:3128'), expect.stringContaining('公网已关闭')])

    await fill(LIMIT, '400000')
    now = { ...now, daily_token_limit: 500000, public: { enabled: true, approval_no: '文号', changed_by: { id: 8, display_name: '李敏' }, changed_at: '2026-12-20T02:00:00Z' } }
    await click('.quota button', '保存')
    await shows('配额刚被别人改过')
    expect(sent(PUT)).toHaveLength(1)
    expect([card(), providers()]).toEqual([expect.stringContaining('关闭公网大模型'), expect.not.stringContaining('公网已关闭')])
  })

  it('没有变时不用重新取提供方和能力路由；公网卡片没有取到时照样写没有取到', async () => {
    await open(ModelsPage)
    const count = (path: string): number => calls.filter((c) => c.method === 'GET' && c.path === path).length
    await fill(LIMIT, '300000')
    await click('.quota button', '保存')
    expect([count('/admin/ai/providers'), count('/admin/ai/routes')]).toEqual([1, 1])

    on('GET /admin/ai/sensitive-words', () => {
      throw new ApiError(503, 'unavailable', '服务暂时不可用')
    })
    await open(ModelsPage)
    await fill(LIMIT, '400000')
    await click('.quota button', '保存')
    await shows('配额已保存')
    expect(card()).toContain('公网大模型的设置没有取到')
    expect([...document.querySelectorAll('.public button')].filter(visible).map((b) => b.textContent!.trim())).toEqual(['重新加载'])
    expect(pageText()).not.toContain('现在所有 AI 请求只用内网平台的模型')
  })
})
