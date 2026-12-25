/** 模型与路由 · 公网大模型卡片：显示什么，出网代理。 */
import { ApiError } from '@im/core'
import type { AISettings, AISettingsUpdateRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ModelsPage from '../ai/ModelsPage.vue'
import PublicCard from '../ai/PublicCard.vue'
import { FOUR, onPublic, provider, publicProvider, route, settings, words } from './ai-data'
import { DEPTS, byText, click, fill, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const PUT = 'PUT /admin/ai/settings'
const WORDS = 'GET /admin/ai/sensitive-words'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const rows = (): string[] => [...document.querySelectorAll('.public dt')].map((t) => `${squash(t.textContent)}：${[...t.nextElementSibling!.children].map((c) => squash(c.textContent)).join('|') || squash(t.nextElementSibling!.textContent)}`)
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
const dialog = (): string => squash([...document.querySelectorAll('.el-dialog')].filter(visible).at(-1)?.textContent)
const closed = (): Promise<void> => vi.waitFor(() => expect(dialog()).toBe(''))
const by = { id: 9, display_name: '王强' }

let now: AISettings
beforeEach(() => {
  reset()
  onPublic()
  now = settings()
  on('GET /admin/ai/settings', () => now)
  on('GET /admin/ai/routes', () => ({ items: FOUR.map((f) => route(f)) }))
  on('GET /admin/ai/providers', () => ({ items: [provider(), publicProvider({ use_proxy: !!now.proxy_url })] }))
  on('GET /admin/depts', () => ({ items: DEPTS }))
  on(PUT, (req: AISettingsUpdateRequest) => (now = { ...now, ...req }))
})

describe('卡片', () => {
  it('写明总开关、脱敏规则、敏感词和出网代理；从来没有开过的不写开关记录', async () => {
    await open(PublicCard, { providers: [] })
    expect(squash(document.querySelector('.public .status-tag')?.textContent)).toBe('已关闭')
    expect(rows()).toEqual(['脱敏规则：手机号|邮箱', expect.stringContaining('敏感词：内置 0 个，补充 2 个'), '出网代理：不用，直接连公网|修改'])
    expect(pageText()).toContain('现在所有 AI 请求只用内网平台的模型')
    expect(pageText()).not.toContain('审计员')
  })

  it('开着的写批准文号、谁开的；关着的写上次的；代理写谁在用', async () => {
    const today = new Date(new Date().setHours(10, 48)).toISOString()
    now = settings({ proxy_url: 'http://proxy.example:3128', public: { enabled: true, approval_no: '保密〔2027〕3 号', changed_by: by, changed_at: today } })
    await open(PublicCard, { providers: [publicProvider(), publicProvider({ id: 4, name: '另一家' }), publicProvider({ id: 5, name: '直连的', use_proxy: false })] })
    expect(squash(document.querySelector('.public .status-tag')?.textContent)).toBe('已开启，按能力和部门开放')
    expect(rows().slice(2)).toEqual(['出网代理：http://proxy.example:3128|DeepSeek、另一家经它访问|修改', '开关记录：批准文号 保密〔2027〕3 号 · 王强 今天 10:48 开启'])
    expect(pageText()).toContain('关闭后马上停止向公网发送')
    now = { ...now, public: { ...now.public, enabled: false } }
    await open(PublicCard, { providers: [] })
    expect(rows().slice(2)).toEqual([expect.stringContaining('|还没有提供方用它'), '开关记录：上次的批准文号 保密〔2027〕3 号 · 王强 今天 10:48 关闭'])
  })

  it('没有敏感词时提醒；没有取到时可以重新加载', async () => {
    on(WORDS, () => words({ custom: [] }))
    await open(PublicCard, { providers: [] })
    expect(rows()[1]).toContain('敏感词：还没有敏感词，不能开启公网大模型')
    on(WORDS, () => {
      throw new ApiError(503, 'unavailable', '服务暂时不可用')
    })
    await open(PublicCard, { providers: [] })
    await shows('公网大模型的设置没有取到')
    expect(rows()).toEqual([])
    on(WORDS, () => words())
    await click('button', '重新加载')
    expect(rows()).toHaveLength(3)
  })
})

describe('出网代理', () => {
  const OTHERS = { daily_token_limit: 200000, on_overload: 'queue', context_rounds: 20 }
  const change = async (url: string): Promise<void> => {
    await click('.public button', '修改出网代理')
    await fill('代理地址', url)
    await click('.el-dialog button', '保存')
  }

  it('只换代理地址，额度这些用最新的；地址不对的写在下面', async () => {
    await open(PublicCard, { providers: [] })
    await click('.public button', '修改出网代理')
    await fill('代理地址', ' http://proxy.example:3128 ')
    now = settings({ daily_token_limit: 5000, on_overload: 'fallback', context_rounds: 10 })
    await click('.el-dialog button', '保存')
    expect(sent(PUT)).toEqual([{ daily_token_limit: 5000, on_overload: 'fallback', context_rounds: 10, proxy_url: 'http://proxy.example:3128' }])
    await shows('出网代理已保存')
    await closed()
    expect(pageText()).toContain('http://proxy.example:3128还没有提供方用它')
    on(PUT, () => {
      throw new ApiError(400, 'invalid_request', '参数不对', { fields: { proxy_url: 'invalid' } })
    })
    await change('proxy:3128')
    await shows('要以 http:// 或 https:// 开头，只写主机和端口，不能带用户名和口令')
    await click('.el-dialog button', '取消')
    await closed()
    // 没有改动的不提交
    await click('.public button', '修改出网代理')
    await click('.el-dialog button', '保存')
    await closed()
    expect(sent(PUT)).toHaveLength(2)
  })

  it('清空时写明哪些提供方改为直连，确认后提供方列表跟着变；没有提供方用的不用确认', async () => {
    now = settings({ proxy_url: 'http://proxy.example:3128' })
    await open(ModelsPage)
    expect(pageText()).toContain('经单位出网代理')
    await change('')
    expect(box()).toMatch(/^清空出网代理不再使用出网代理？“DeepSeek”改为直接连公网。请先确认防火墙已经按域名放行/)
    await click('.el-message-box button', '取消')
    expect(sent(PUT)).toEqual([])
    await click('.el-dialog button', '保存')
    await click('.el-message-box button', '清空')
    expect(sent(PUT)).toEqual([{ ...OTHERS, proxy_url: '' }])
    await shows('出网代理已清空')
    await closed()
    expect(document.querySelector('.providers')!.textContent).not.toContain('经单位出网代理')
    now = settings({ proxy_url: 'http://proxy.example:3128' })
    on('GET /admin/ai/providers', () => ({ items: [provider()] }))
    await open(ModelsPage)
    await change('')
    expect([box(), sent(PUT).length]).toEqual(['', 2])
  })

  it('别人刚改过代理的，换成最新的、说明一下，不提交；确认框开着时改的也一样', async () => {
    now = settings({ proxy_url: 'http://a.example:1' })
    await open(PublicCard, { providers: [] })
    await click('.public button', '修改出网代理')
    await fill('代理地址', 'http://mine.example:1')
    now = settings({ proxy_url: 'http://b.example:1' })
    await click('.el-dialog button', '保存')
    await shows('AI 设置刚被别人改过：“出网代理”已换成最新的，你在这一项的修改没有保留，请核对后重新修改')
    expect((byText('input', '代理地址') as HTMLInputElement).value).toBe('http://b.example:1')
    await fill('代理地址', '')
    await click('.el-dialog button', '保存')
    now = settings({ proxy_url: 'http://c.example:1' })
    await click('.el-message-box button', '清空')
    expect((byText('input', '代理地址') as HTMLInputElement).value).toBe('http://c.example:1')
    await fill('代理地址', '')
    await click('.el-dialog button', '保存')
    on('GET /admin/ai/providers', () => ({ items: [publicProvider(), publicProvider({ id: 4, name: '另一家' })] }))
    await click('.el-message-box button', '清空')
    await shows('用出网代理的提供方刚变了，请核对后再保存')
    expect([sent(PUT), !!dialog()]).toEqual([[], true])
  })
})

describe('弹窗的打开和保存', () => {
  const url = (): string | undefined => document.querySelector<HTMLInputElement>('.el-dialog input')?.value
  const show = (): Promise<void> => click('.public button', '修改出网代理')

  it('取到以前看不到内容、不能保存；关上重开，晚到的不要；没取到就关上，可以再开', async () => {
    await open(PublicCard, { providers: [] })
    const waiting: Array<{ ok: (v: unknown) => void; fail: (e: unknown) => void }> = []
    on('GET /admin/ai/settings', () => new Promise((ok, fail) => waiting.push({ ok, fail })))
    await show()
    expect([url(), (byText('.el-dialog button', '保存') as HTMLButtonElement).disabled]).toEqual([undefined, true])
    await click('.el-dialog button', '取消')
    await closed()
    waiting[0]!.fail(new ApiError(503, 'unavailable', '服务暂时不可用'))
    await settle()
    expect(document.querySelectorAll('.el-message')).toHaveLength(0)
    for (let i = 0; i < 2; i++) {
      await show()
      await click('.el-dialog button', '取消')
      await closed()
    }
    await show()
    waiting[1]!.ok(settings({ proxy_url: 'http://old.example:1' }))
    await settle()
    expect(url()).toBeUndefined()
    waiting[3]!.ok(settings({ proxy_url: 'http://new.example:1' }))
    await settle()
    waiting[2]!.ok(settings({ proxy_url: 'http://old.example:1' }))
    await settle()
    expect(url()).toBe('http://new.example:1')
    await click('.el-dialog button', '取消')
    await closed()
    await show()
    waiting[4]!.fail(new ApiError(503, 'unavailable', '服务暂时不可用'))
    await closed()
    expect(pageText()).toContain('服务暂时不可用')
    on('GET /admin/ai/settings', () => now)
    await show()
    expect(url()).toBe('')
  })

  it('保存时不能关、不能再改；双击的第二下不算', async () => {
    await open(PublicCard, { providers: [] })
    await show()
    await fill('代理地址', 'http://proxy.example:3128')
    byText('.el-dialog button', '保存').dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 2 }))
    await settle()
    expect(sent(PUT)).toEqual([])
    let done!: (v: unknown) => void
    on(PUT, () => new Promise((ok) => (done = ok)))
    await click('.el-dialog button', '保存')
    expect((byText('.el-dialog button', '取消') as HTMLButtonElement).disabled).toBe(true)
    expect(document.querySelector('.el-dialog .content')!.hasAttribute('inert')).toBe(true)
    document.querySelector<HTMLElement>('.el-dialog__headerbtn')!.click()
    await settle()
    expect(dialog()).not.toBe('')
    done(settings({ proxy_url: 'http://proxy.example:3128' }))
    await closed()
    expect(sent(PUT)).toHaveLength(1)
  })
})
