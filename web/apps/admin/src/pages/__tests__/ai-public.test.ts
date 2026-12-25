/** 模型与路由 · 公网大模型卡片：显示什么，出网代理，总开关的开启和关闭。 */
import { ApiError } from '@im/core'
import type { AIPublicEnableRequest, AIPublicSwitch, AIRoute, AISettings, AISettingsUpdateRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ModelsPage from '../ai/ModelsPage.vue'
import PublicCard from '../ai/PublicCard.vue'
import { FOUR, onPublic, provider, publicModel, publicProvider, route, settings, words } from './ai-data'
import { DEPTS, byText, click, fill, menuItem, open, pageText, reset, settle, shows, visible } from './fake'
import { calls, on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const ENABLE = 'POST /admin/ai/public/enable'
const DISABLE = 'POST /admin/ai/public/disable'
const PUT = 'PUT /admin/ai/settings'
const WORDS = 'GET /admin/ai/sensitive-words'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const rows = (): string[] => [...document.querySelectorAll('.public dt')].map((t) => `${squash(t.textContent)}：${[...t.nextElementSibling!.children].map((c) => squash(c.textContent)).join('|') || squash(t.nextElementSibling!.textContent)}`)
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
const dialog = (): string => squash([...document.querySelectorAll('.el-dialog')].filter(visible).at(-1)?.textContent)
const closed = (): Promise<void> => vi.waitFor(() => expect(dialog()).toBe(''))
const tag = (): string => squash(document.querySelector('.public .status-tag')?.textContent)
const sure = (): HTMLButtonElement => byText('.el-dialog button', '确认开启') as HTMLButtonElement
const ask = (): Promise<void> => click('.public button', '开启公网大模型…')
async function know(): Promise<void> {
  document.querySelector<HTMLElement>('.el-dialog .el-checkbox input')!.click()
  await settle()
}
const by = { id: 9, display_name: '王强' }
const at = '2026-12-20T02:00:00Z'
const ON = '已开启，按能力和部门开放'
/** 公网卡片上的按钮。 */
const buttons = (): string[] => [...document.querySelectorAll('.public button')].filter((b) => !b.closest('.el-dialog')).map((b) => squash(b.textContent))
/** 等提示条出来：卡片的标题和状态连起来也是“公网大模型已关闭”，不能在整页里找。 */
const toast = (text: string): Promise<void> => vi.waitFor(() => expect([...document.querySelectorAll('.el-message')].map((m) => squash(m.textContent))).toContain(text))
/** 能力路由里的一行。 */
const line = (name: string): string => squash([...document.querySelectorAll('.routes .el-table__body tr')].find((r) => r.textContent!.includes(name))?.textContent)
const other = (enabled: boolean, changed_at: string): AIPublicSwitch => ({ enabled, approval_no: '别人的文号', changed_by: { id: 8, display_name: '李敏' }, changed_at })
const down = (): never => {
  throw new ApiError(503, 'unavailable', '服务暂时不可用')
}

let now: AISettings
let items: AIRoute[]
const turn = (state: AIPublicSwitch): AIPublicSwitch => (now = { ...now, public: state }).public
beforeEach(() => {
  reset()
  onPublic()
  now = settings()
  items = FOUR.map((f) => route(f))
  on('GET /admin/ai/settings', () => now)
  on('GET /admin/ai/routes', () => ({ items }))
  on('GET /admin/ai/providers', () => ({ items: [provider(), publicProvider({ status: now.public.enabled ? 'ok' : 'public_off', use_proxy: !!now.proxy_url })] }))
  on('GET /admin/depts', () => ({ items: DEPTS }))
  on(ENABLE, ({ approval_no }: AIPublicEnableRequest) => turn(now.public.enabled ? now.public : { enabled: true, approval_no, changed_by: by, changed_at: at }))
  on(DISABLE, () => turn({ ...now.public, enabled: false, changed_by: by, changed_at: at }))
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
    expect(squash(document.querySelector('.public .status-tag')?.textContent)).toBe(ON)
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
    on(WORDS, () => words({ builtin: ['示例'], custom: [] }))
    await open(PublicCard, { providers: [] })
    expect(rows()[1]).toContain('敏感词：内置 1 个，补充 0 个')
    on(WORDS, down)
    await open(PublicCard, { providers: [] })
    await shows('公网大模型的设置没有取到')
    // 不知道开没开，状态、说明和开关按钮都不出现
    expect([rows(), tag(), buttons()]).toEqual([[], '', ['重新加载']])
    expect(pageText()).not.toContain('现在所有 AI 请求')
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

describe('开启', () => {
  it('要填文号、要勾选；开启后提供方和路由表的说明跟着变', async () => {
    items[0] = route('chat', { fallback: publicModel, allow_public: true, public_depts: [{ id: 32, name: '运维组' }] })
    items[1] = route('summary', { allow_public: true })
    items[2] = route('writing', { selectable_models: [publicModel], allow_public: true, public_scope: 'all' })
    items[3] = route('kb', { fallback: publicModel, public_scope: 'all' })
    await open(ModelsPage)
    expect(pageText()).toContain('公网大模型没开，用不上')
    await ask()
    expect(dialog()).toContain('这些能力已经开放公网，开启后马上生效： 对话助手：信息技术部 / 运维组（含下级部门）写作辅助：全员保密部门批准文号')
    expect(dialog()).not.toMatch(/会话总结|知识库问答/) // 没有选部门的、没有允许公网的不列
    expect(sure().disabled).toBe(true)
    await know()
    await click('.el-dialog button', '确认开启')
    await shows('请填写批准文号')
    expect(sent(ENABLE)).toEqual([])
    await fill('保密部门批准文号', ' 保密〔2027〕3 号 ')
    await click('.el-dialog button', '确认开启')
    expect(sent(ENABLE)).toEqual([{ approval_no: '保密〔2027〕3 号', acknowledged: true }])
    await closed()
    expect([tag(), box()]).toEqual([ON, ''])
    expect(pageText()).toContain('批准文号 保密〔2027〕3 号 · 王强')
    expect(pageText()).not.toContain('公网大模型没开，用不上')
    expect(squash([...document.querySelectorAll('.el-message')].at(-1)?.textContent)).toBe('公网大模型已开启')
  })

  it('还没有能力开放公网时，说明还要逐项开放；重开时上次填的没有了', async () => {
    await open(PublicCard, { providers: [] })
    await ask()
    expect(dialog()).toContain('开启只是总开关；还要在“能力路由”里按能力和部门逐项开放')
    await know()
    await fill('保密部门批准文号', '旧的')
    await click('.el-dialog button', '取消')
    await closed()
    await ask()
    expect([sure().disabled, (byText('input', '保密部门批准文号') as HTMLInputElement).value]).toEqual([true, ''])
    await know()
    await fill('保密部门批准文号', '新的')
    await click('.el-dialog button', '确认开启')
    await shows('公网大模型已开启，请到“能力路由”里按能力和部门开放')
  })

  it('填的时候能力路由变了，先换成最新的再确认；路由表也跟着变', async () => {
    await open(ModelsPage)
    await ask()
    await know()
    await fill('保密部门批准文号', '文号')
    items = [...items.slice(0, 3), route('kb', { fallback: publicModel, allow_public: true, public_scope: 'all' })]
    await click('.el-dialog button', '确认开启')
    await shows('能力路由或提供方刚被别人改过，已换成最新的，请核对后再开启')
    expect([dialog(), sent(ENABLE)]).toEqual([expect.stringContaining('开启后马上生效： 知识库问答：全员'), []])
    expect(line('知识库问答')).toMatch(/deepseek-chatDeepSeek · 公网大模型没开，用不上不能选允许全员/)
    await click('.el-dialog button', '确认开启')
    expect(sent(ENABLE)).toHaveLength(1)
    await closed()
    expect(line('知识库问答')).toMatch(/deepseek-chatDeepSeek · 第三方公网不能选允许全员/)
  })

  it('没有能用的公网模型的单独写，不说马上生效；别人刚启用了提供方也要重新核对', async () => {
    items[0] = route('chat', { allow_public: true, public_scope: 'all' })
    items[1] = route('summary', { fallback: publicModel, allow_public: true, public_depts: [{ id: 4, name: '综合办公室' }] })
    let enabled = false
    on('GET /admin/ai/providers', () => ({ items: [provider(), publicProvider({ enabled, status: enabled ? 'public_off' : 'disabled' })] }))
    await open(ModelsPage)
    await ask()
    expect(dialog()).toContain('大模型这些能力已经开放公网，但还没有能用的公网模型，有了以后马上生效： 对话助手：全员会话总结：综合办公室（含下级部门）保密部门')
    expect(dialog()).not.toContain('开启后马上生效')
    await know()
    await fill('保密部门批准文号', '文号')
    enabled = true
    await click('.el-dialog button', '确认开启')
    await shows('能力路由或提供方刚被别人改过')
    expect([dialog(), sent(ENABLE)]).toEqual([expect.stringContaining('开启后马上生效： 会话总结：综合办公室（含下级部门）这些能力已经开放公网，但还没有能用的公网模型，有了以后马上生效： 对话助手：全员'), []])
    // 只有还没生效的那一组变了，也要重新核对
    items[2] = route('writing', { allow_public: true, public_scope: 'all' })
    await click('.el-dialog button', '确认开启')
    expect([dialog(), sent(ENABLE)]).toEqual([expect.stringContaining('对话助手：全员写作辅助：全员'), []])
    enabled = false
    await click('.el-dialog button', '确认开启')
    await click('.el-dialog button', '确认开启')
    await shows('公网大模型已开启；已开放的能力还没有能用的公网模型，请到“能力路由”里选')
  })

  it('知识库问答自己没有公网模型，别的能力有：写明它的回答会一起发往公网；别的都没有时才算没生效', async () => {
    items[3] = route('kb', { allow_public: true, public_scope: 'all' })
    items[0] = route('chat', { fallback: publicModel, allow_public: true, public_scope: 'all' })
    await open(PublicCard, { providers: [] })
    await ask()
    expect(dialog()).toContain('开启后马上生效： 对话助手：全员知识库问答：全员。它自己还没有能用的公网模型，但它的回答会随上面的能力一起发往公网')
    expect(dialog()).not.toContain('有了以后马上生效')
    await click('.el-dialog button', '取消')
    await closed()
    items[0] = route('chat', { fallback: publicModel })
    await ask()
    expect(dialog()).toContain('但还没有能用的公网模型，有了以后马上生效： 知识库问答：全员保密部门')
    expect(dialog()).not.toContain('开启后马上生效')
    await click('.el-dialog button', '取消')
    await closed()
    // 自己有公网模型的照常列，不用另外说明
    items[3] = route('kb', { fallback: publicModel, allow_public: true, public_scope: 'all' })
    await ask()
    expect(dialog()).toContain('开启后马上生效： 知识库问答：全员保密部门')
  })

  it('没有敏感词时不能开启；填的时候被别人清空了也说明', async () => {
    on(WORDS, () => words({ custom: [] }))
    await open(PublicCard, { providers: [] })
    await ask()
    await know()
    expect([dialog(), sure().disabled]).toEqual([expect.stringContaining('敏感词表还是空的，不能开启'), true])
    await click('.el-dialog button', '取消')
    await closed()
    on(WORDS, () => words({ builtin: ['示例'], custom: [] }))
    await ask()
    await know()
    await fill('保密部门批准文号', '文号')
    on(ENABLE, () => {
      throw new ApiError(400, 'ai_public_confirm_required', '缺少内容', { missing: ['sensitive_words'] })
    })
    await click('.el-dialog button', '确认开启')
    expect([dialog(), sure().disabled]).toEqual([expect.stringContaining('敏感词表还是空的，不能开启'), true])
    expect(document.querySelectorAll('.el-message')).toHaveLength(0)
  })

  it('接口说文号不对的写在下面，别的用提示条说', async () => {
    await open(PublicCard, { providers: [] })
    await ask()
    await know()
    await fill('保密部门批准文号', '文号')
    let error = new ApiError(400, 'ai_public_confirm_required', '缺少内容', { missing: ['approval_no'] })
    on(ENABLE, () => {
      throw error
    })
    await click('.el-dialog button', '确认开启')
    await shows('请填写批准文号')
    error = new ApiError(400, 'invalid_request', '参数不对', { fields: { approval_no: 'too_long' } })
    await click('.el-dialog button', '确认开启')
    await shows('最多 64 个字')
    expect(document.querySelectorAll('.el-message')).toHaveLength(0)
    error = new ApiError(429, 'too_many_requests', '操作太频繁')
    await click('.el-dialog button', '确认开启')
    await shows('操作太频繁')
    const asked = sent('GET /admin/ai/settings').length
    error = new ApiError(503, 'unavailable', '服务暂时不可用')
    await click('.el-dialog button', '确认开启')
    await shows('没有开启成功，重新取到的状态还是已关闭，请稍后再试')
    expect([tag(), !!dialog(), sent('GET /admin/ai/settings').length - asked]).toEqual(['已关闭', true, 2]) // 提交前一次，出错后一次
  })

  it('没有收到结果时重新取：已经开启的照样算开启；取不到时不写“已关闭”', async () => {
    const lost = (): never => {
      turn({ enabled: true, approval_no: '文号', changed_by: by, changed_at: at })
      throw new TypeError('Failed to fetch')
    }
    const submit = async (): Promise<void> => {
      await ask()
      await know()
      await fill('保密部门批准文号', '文号')
      await click('.el-dialog button', '确认开启')
    }
    items[0] = route('chat', { fallback: publicModel, allow_public: true, public_scope: 'all' })
    on(ENABLE, lost)
    await open(ModelsPage)
    await submit()
    await closed()
    await shows('公网大模型已开启')
    expect([tag(), buttons().at(-1), line('对话助手')]).toEqual([ON, '关闭公网大模型', expect.stringContaining('DeepSeek · 第三方公网')])
    expect(pageText()).not.toContain('现在所有 AI 请求只用内网平台的模型')

    now = settings()
    await open(ModelsPage)
    on(ENABLE, () => {
      on('GET /admin/ai/settings', down)
      return lost()
    })
    await submit()
    await shows('没有收到结果，公网大模型可能已经开启，请重新加载后看现在的状态')
    expect([tag(), !!dialog(), buttons()]).toEqual(['', true, ['重新加载']])
    await click('.el-dialog button', '取消')
    const before = calls.length
    await click('.public button', '重新加载')
    // 还是取不到：不用重新取提供方和能力路由
    expect([tag(), calls.slice(before).map((c) => c.path)]).toEqual(['', ['/admin/ai/settings', '/admin/ai/sensitive-words']])
    on('GET /admin/ai/settings', () => now)
    await click('.public button', '重新加载')
    // 提供方和能力路由也重新取，同一页说的一样
    await vi.waitFor(() => expect(line('对话助手')).toContain('DeepSeek · 第三方公网'))
    expect([tag(), document.querySelector('.providers')!.textContent]).toEqual([ON, expect.not.stringContaining('公网已关闭')])
  })

  it('别人已经开启的，写明用的是别人填的文号', async () => {
    await open(PublicCard, { providers: [] })
    await ask()
    await know()
    await fill('保密部门批准文号', '我的文号')
    turn(other(true, at))
    await click('.el-dialog button', '确认开启')
    expect(box()).toMatch(/^公网大模型已经开着李敏已经开启，批准文号是 别人的文号，你填的没有用上。要换批准文号，先关闭再开启。/)
    expect(tag()).toBe(ON)
    expect(rows().at(-1)).toMatch(/^开关记录：批准文号 别人的文号 · 李敏 /)
  })

  it('打开时已经被别人开启的，写明谁开的、不能再开，取消后卡片也是开着的', async () => {
    await open(ModelsPage)
    turn(other(true, at))
    on(WORDS, () => words({ custom: ['一'] }))
    await ask()
    expect(dialog()).toMatch(/公网大模型已经开着：批准文号 别人的文号 · 李敏 .* 开启。要换批准文号，先关闭再开启。/)
    expect([sure().disabled, document.querySelector('.el-dialog input')]).toEqual([true, null])
    await click('.el-dialog button', '取消')
    await closed()
    expect([tag(), buttons().at(-1), rows()[1]]).toEqual([ON, '关闭公网大模型', expect.stringContaining('补充 1 个')])
    expect(document.querySelector('.providers')!.textContent).not.toContain('公网已关闭')
  })

  it('填的时候别人开启又关闭的，写明是谁关的，核对后才能再开', async () => {
    await open(PublicCard, { providers: [] })
    await ask()
    await know()
    await fill('保密部门批准文号', '文号')
    turn(other(false, new Date(new Date().setHours(9, 5)).toISOString()))
    await click('.el-dialog button', '确认开启')
    await shows('李敏 今天 09:05 关闭了公网大模型，请核对后再开启')
    expect([sent(ENABLE), !!dialog(), rows().at(-1)]).toEqual([[], true, '开关记录：上次的批准文号 别人的文号 · 李敏 今天 09:05 关闭'])
    await click('.el-dialog button', '确认开启')
    expect(sent(ENABLE)).toHaveLength(1)
  })
})

describe('别人刚开关过', () => {
  it('提供方列表看得出来的，卡片重新取；取不到时不留着原来的状态', async () => {
    await open(ModelsPage)
    expect(tag()).toBe('已关闭')
    now = { ...now, public: other(true, at), proxy_url: 'http://b.example:1' }
    on('POST /admin/ai/providers/3/test', () => ({ ok: true, model: 'deepseek-chat', latency_ms: 80 }))
    ;(await menuItem('DeepSeek的更多操作', '测试连接')).click()
    await vi.waitFor(() => expect(tag()).toBe(ON))
    expect([buttons().at(-1), rows()[2]]).toEqual(['关闭公网大模型', expect.stringContaining('http://b.example:1')])
    now = settings()
    on('GET /admin/ai/settings', down)
    ;(await menuItem('DeepSeek的更多操作', '测试连接')).click()
    await shows('公网大模型的设置没有取到')
    expect(tag()).toBe('')
  })

  it('提供方列表和卡片对得上时不用重新取；停用的公网提供方看不出总开关，也不用', async () => {
    const taken = (): number => calls.filter((c) => `${c.method} ${c.path}` === 'GET /admin/ai/settings').length
    on('POST /admin/ai/providers/3/test', () => ({ ok: true, model: 'deepseek-chat', latency_ms: 80 }))
    await open(ModelsPage)
    const first = taken()
    ;(await menuItem('DeepSeek的更多操作', '测试连接')).click()
    await shows('连接正常')
    expect(taken()).toBe(first)
    on('GET /admin/ai/providers', () => ({ items: [provider(), publicProvider({ enabled: false, status: 'disabled' })] }))
    ;(await menuItem('DeepSeek的更多操作', '测试连接')).click()
    await vi.waitFor(() => expect(document.querySelector('.providers')!.textContent).toContain('已停用'))
    expect([taken(), tag()]).toEqual([first, '已关闭'])
  })

  it('打开出网代理、敏感词弹窗时取到的，取消了也给卡片', async () => {
    await open(ModelsPage)
    now = { ...now, public: other(true, at), proxy_url: 'http://b.example:1' }
    await click('.public button', '修改出网代理')
    await click('.el-dialog button', '取消')
    await closed()
    expect([tag(), rows()[2]]).toEqual([ON, '出网代理：http://b.example:1|DeepSeek经它访问|修改'])
    expect(document.querySelector('.providers')!.textContent).not.toContain('公网已关闭')
    on(WORDS, () => words({ custom: ['一'] }))
    await click('.public button', '查看和补充')
    await click('.el-dialog button', '取消')
    expect(rows()[1]).toContain('补充 1 个')
  })
})

describe('关闭', () => {
  it('先确认，写明会怎样；关了以后提供方跟着变', async () => {
    turn({ enabled: true, approval_no: '文号', changed_by: by, changed_at: at })
    await open(ModelsPage)
    await click('.public button', '关闭公网大模型')
    expect(box()).toMatch(/^关闭公网大模型关闭公网大模型？马上停止向公网发送；正在用公网模型写的回答会中断，已经写出来的保留。已开放公网的能力改用内网平台的模型，没有内网模型的变为不可用。能力路由里的设置还在，下次开启后恢复生效。/)
    await click('.el-message-box button', '取消')
    expect([sent(DISABLE), tag()]).toEqual([[], ON])
    on(DISABLE, () => turn({ ...now.public, enabled: false }))
    await click('.public button', '关闭公网大模型')
    await click('.el-message-box button', '关闭')
    await toast('公网大模型已关闭')
    expect([tag(), document.querySelector('.providers')!.textContent]).toEqual(['已关闭', expect.stringContaining('公网已关闭')])
  })

  it('没有收到结果时重新取现在的状态；取不到时留着关闭按钮，可以马上再点', async () => {
    turn({ enabled: true, approval_no: '文号', changed_by: by, changed_at: at })
    await open(ModelsPage)
    const shut = async (): Promise<void> => {
      await click('.public button', '关闭公网大模型')
      await click('.el-message-box button', '关闭')
    }
    on(DISABLE, () => {
      throw new ApiError(403, 'forbidden', '没有权限')
    })
    await shut()
    await shows('没有权限')
    on(DISABLE, down)
    await shut()
    await shows('没有关闭成功，重新取到的状态还是已开启，请再关闭一次')
    on('GET /admin/ai/settings', down)
    await shut()
    await shows('没有收到结果，也没有取到现在的状态，请再关闭一次')
    expect([tag(), buttons().at(-1)]).toEqual([ON, '关闭公网大模型'])
    on('GET /admin/ai/settings', () => now)
    on(DISABLE, () => {
      turn({ ...now.public, enabled: false })
      throw new TypeError('Failed to fetch')
    })
    await shut()
    await toast('公网大模型已关闭')
    expect([tag(), document.querySelector('.providers')!.textContent]).toEqual(['已关闭', expect.stringContaining('公网已关闭')])
  })
})
