/** 模型与路由 · 能力路由：列表，直接换首选和备选。 */
import { ApiError } from '@im/core'
import type { AIProvider, AIRoute, AIRouteUpdateRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ModelsPage from '../ai/ModelsPage.vue'
import { FOUR, LATER, model, nil, onPublic, provider, publicModel, publicProvider, route } from './ai-data'
import { DEPTS, byText, click, fill, menuItem, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const ROUTES = '/admin/ai/routes'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
/** 每一行：首选、备选（框里的和下面的小字），其余几格照原文。 */
const cells = (): string[] => [...document.querySelectorAll('.routes tbody tr')].map((r) => [...r.querySelectorAll('td')].slice(0, 6).map((c) => squash(c.textContent)).join('|'))
const select = (label: string): HTMLElement => byText('input', label).closest<HTMLElement>('.el-select__wrapper')!
const off = (label: string): boolean => select(label).classList.contains('is-disabled')
const options = (): string[] => [...document.querySelectorAll('.el-select-group__title, .el-select-dropdown__item')].filter(visible).map((o) => squash(o.textContent) + (o.classList.contains('is-disabled') ? '（不能选）' : ''))
async function pick(label: string, option: string): Promise<void> {
  select(label).click()
  await settle()
  await click('.el-select-dropdown__item', option)
}

let providers: AIProvider[]
let items: AIRoute[]
/** 照接口那样整份替换。 */
const put = (feature: string, req: AIRouteUpdateRequest): AIRoute => {
  const full = (m: { provider_id: number; model: string }): typeof publicModel => (m.provider_id === 3 ? publicModel : model(m.model))
  const old = items.find((r) => r.feature === feature)!
  const saved = { ...old, primary: full(req.primary), fallback: req.fallback ? full(req.fallback) : nil, selectable_models: (req.selectable_models ?? []).map(full), updated_at: LATER }
  items = items.map((r) => (r === old ? saved : r))
  return saved
}
beforeEach(() => {
  reset()
  onPublic()
  providers = [provider(), publicProvider()]
  items = FOUR.map((f) => route(f))
  on('GET /admin/ai/providers', () => ({ items: providers }))
  on(`GET ${ROUTES}`, () => ({ items }))
  on('GET /admin/depts', () => ({ items: DEPTS }))
  for (const f of FOUR) on(`PUT ${ROUTES}/${f}`, (req: AIRouteUpdateRequest) => put(f, req))
})

describe('列表', () => {
  it('四项能力的首选、备选、用户可选和公网范围；用不上的写原因', async () => {
    providers.push(provider({ id: 4, name: '旧平台', enabled: false, status: 'disabled', models: ['old'] }))
    items = [
      route('chat', { primary: publicModel, selectable_models: [model('qwen-72b'), publicModel], allow_public: true, public_depts: [{ id: 3, name: '信息技术部' }, { id: 4, name: '综合办公室' }] }),
      route('summary', { fallback: publicModel, public_scope: 'all' }),
      route('writing', { primary: model('old', { provider_id: 4 }), fallback: nil, selectable_models: [model('qwen-32b')], allow_public: true, public_scope: 'all' }),
      route('kb', { primary: nil, fallback: nil, allow_public: true }),
    ]
    await open(ModelsPage)
    expect(cells()).toEqual([
      '对话助手|deepseek-chatDeepSeek · 公网大模型没开，用不上|qwen-32b单位大模型平台 · 内网平台|qwen-72b（单位大模型平台）、deepseek-chat（DeepSeek）|允许|信息技术部、综合办公室',
      '会话总结|qwen-72b单位大模型平台 · 内网平台|deepseek-chatDeepSeek · 没有允许公网，用不上|—|关闭|—',
      '写作辅助|old旧平台 · 已停用，用不上|—|不起作用：qwen-32b（单位大模型平台）|允许|全员',
      '知识库问答|未配置|—|不能选|允许|没有选部门',
    ])
    expect([off('知识库问答 首选模型'), off('知识库问答 备选模型')]).toEqual([false, true])
    expect(document.querySelectorAll('.routes small.warn')).toHaveLength(3)
    // 用户可选最多折两行，放不下的悬停看全文
    const picks = [...document.querySelectorAll<HTMLElement>('.routes .two')]
    const why = '现在只有对话助手和知识库问答能由提问的人选模型'
    expect(picks.map((e) => e.title)).toEqual(['qwen-72b（单位大模型平台）、deepseek-chat（DeepSeek）', why, `不起作用：qwen-32b（单位大模型平台）\n${why}`, '不能选'])
    expect(picks[0]!.closest('.el-tooltip')).toBeNull()
    select('会话总结 首选模型').click()
    await settle()
    expect(options()).toContain('旧平台（内网平台，已停用）')
  })

  it('公网开着时照常写提供方；提供方没有取到时，用着的模型也写得出来', async () => {
    providers = [publicProvider({ status: 'ok' })]
    items = [route('chat', { primary: publicModel, allow_public: true, public_scope: 'all' })]
    await open(ModelsPage)
    expect(cells()[0]).toContain('|deepseek-chatDeepSeek · 第三方公网|qwen-32b单位大模型平台 · 内网平台|')
    expect(document.querySelector('.routes small.warn')).toBeNull()
    select('对话助手 首选模型').click()
    await settle()
    expect(options()).toEqual(['DeepSeek（第三方公网）', 'deepseek-chat', '单位大模型平台（内网平台）', 'qwen-32b（和备选对调）'])
  })

  it('没有对任何部门开放的、现在不可用的也写明；同名的模型看得出是哪个提供方的', async () => {
    providers = [provider({ status: 'down' }), publicProvider({ status: 'ok' })]
    const twin = model('qwen-72b', { provider_id: 3, provider_name: 'DeepSeek' })
    items = [
      route('chat', { primary: publicModel, allow_public: true, selectable_models: [model('qwen-72b'), twin] }),
      route('summary', { primary: publicModel, fallback: nil, allow_public: true, public_depts: [{ id: 3, name: '信息技术部' }] }),
    ]
    await open(ModelsPage)
    expect(cells()).toEqual([
      '对话助手|deepseek-chatDeepSeek · 没有对部门开放，用不上|qwen-32b单位大模型平台 · 现在不可用|qwen-72b（单位大模型平台）、qwen-72b（DeepSeek）|允许|没有选部门',
      '会话总结|deepseek-chatDeepSeek · 第三方公网|—|—|允许|信息技术部',
    ])
    expect(document.querySelectorAll('.routes small.warn')).toHaveLength(2)
  })

  it('开放范围写部门的上级；部门没有取到时写名称', async () => {
    items[0] = route('chat', { allow_public: true, public_depts: [{ id: 32, name: '运维组' }, { id: 77, name: '新部门' }] })
    await open(ModelsPage)
    expect(cells()[0]).toContain('|允许|信息技术部 / 运维组、新部门')
    on('GET /admin/depts', () => {
      throw new ApiError(500, 'internal', '服务器内部错误')
    })
    await open(ModelsPage)
    expect(cells()[0]).toContain('|允许|运维组、新部门')
  })

  it('没有取到时说清楚', async () => {
    on(`GET ${ROUTES}`, () => {
      throw new ApiError(500, 'internal', '服务器内部错误')
    })
    await open(ModelsPage)
    expect(pageText()).toContain('没有取到能力路由，请刷新页面重试')
  })
})

describe('换模型', () => {
  it('选了就保存，别的设置原样带上', async () => {
    items[0] = route('chat', { selectable_models: [publicModel], allow_public: true, public_scope: 'all', public_depts: [{ id: 3, name: '信息技术部' }] })
    providers[0]!.models.push('a:b')
    await open(ModelsPage)
    select('对话助手 首选模型').click()
    await settle()
    expect(options()).toEqual(['单位大模型平台（内网平台）', 'qwen-72b', 'qwen-32b（和备选对调）', 'a:b', 'DeepSeek（第三方公网）', 'deepseek-chat'])
    await click('.el-select-dropdown__item', 'a:b')
    const rest = { selectable_models: [{ provider_id: 3, model: 'deepseek-chat' }], allow_public: true, public_scope: 'all', public_dept_ids: [3] }
    expect(sent(`PUT ${ROUTES}/chat`)).toEqual([{ ...rest, primary: { provider_id: 1, model: 'a:b' }, fallback: { provider_id: 1, model: 'qwen-32b' } }])
    await shows('“对话助手”的首选模型换成了 a:b（单位大模型平台）')
    expect(cells()[0]).toContain('对话助手|a:b单位大模型平台')
    await pick('对话助手 备选模型', '—')
    expect(sent(`PUT ${ROUTES}/chat`)[1]).toMatchObject({ primary: { provider_id: 1, model: 'a:b' }, fallback: undefined })
    await shows('“对话助手”不用备选模型了')
    expect(cells()[0]).toContain('|—|')
  })

  it('选了另一格正在用的，两个对调，只提交一次；没有备选时不能选首选', async () => {
    await open(ModelsPage)
    await pick('对话助手 首选模型', 'qwen-32b（和备选对调）')
    const swapped = { primary: { provider_id: 1, model: 'qwen-32b' }, fallback: { provider_id: 1, model: 'qwen-72b' } }
    expect(sent(`PUT ${ROUTES}/chat`)).toEqual([expect.objectContaining(swapped)])
    await shows('“对话助手”的首选和备选对调了：首选 qwen-32b（单位大模型平台），备选 qwen-72b（单位大模型平台）')
    expect(cells()[0]).toContain('对话助手|qwen-32b单位大模型平台 · 内网平台|qwen-72b单位大模型平台')
    await pick('对话助手 备选模型', 'qwen-32b（和首选对调）')
    expect(sent(`PUT ${ROUTES}/chat`)).toEqual([expect.objectContaining(swapped), expect.objectContaining({ primary: swapped.fallback, fallback: swapped.primary })])
    await pick('对话助手 备选模型', '—')
    select('对话助手 备选模型').click()
    await settle()
    expect(options()).toContain('qwen-72b（已是首选）（不能选）')
  })

  it('首选临时换成用户可选的，再换回来，可选的还在', async () => {
    items[0] = route('chat', { selectable_models: [publicModel] })
    await open(ModelsPage)
    await pick('对话助手 首选模型', 'deepseek-chat')
    await pick('对话助手 首选模型', 'qwen-72b')
    expect(sent(`PUT ${ROUTES}/chat`).map((r) => (r as AIRouteUpdateRequest).selectable_models)).toEqual([[{ provider_id: 3, model: 'deepseek-chat' }], [{ provider_id: 3, model: 'deepseek-chat' }]])
    expect(cells()[0]).toContain('|deepseek-chat（DeepSeek）|')
  })

  it('还没有配置过的，先选首选，再选备选', async () => {
    items[3] = route('kb', { primary: nil, fallback: nil, updated_at: nil })
    await open(ModelsPage)
    await pick('知识库问答 首选模型', 'qwen-32b')
    expect(sent(`PUT ${ROUTES}/kb`)).toEqual([{ primary: { provider_id: 1, model: 'qwen-32b' }, fallback: undefined, selectable_models: [], allow_public: false, public_scope: 'depts', public_dept_ids: [] }])
    expect(off('知识库问答 备选模型')).toBe(false)
  })

  it('别人刚改过这项能力时不提交，换成最新的；改的是别的能力就照常', async () => {
    await open(ModelsPage)
    items = [route('chat', { primary: model('qwen-32b'), fallback: nil, updated_at: LATER }), ...items.slice(1)]
    await pick('会话总结 备选模型', '—')
    expect(sent(`PUT ${ROUTES}/summary`)).toHaveLength(1)
    items = [items[0]!, items[1]!, route('writing', { allow_public: true, updated_at: LATER }), items[3]!]
    await pick('写作辅助 首选模型', 'deepseek-chat')
    expect(sent(`PUT ${ROUTES}/writing`)).toHaveLength(0)
    await shows('“写作辅助”刚被别人改过，已换成最新的，请核对后再选')
    expect(cells()[2]).toBe('写作辅助|qwen-72b单位大模型平台 · 内网平台|qwen-32b单位大模型平台 · 内网平台|—|允许|没有选部门')
    await pick('写作辅助 首选模型', 'deepseek-chat')
    expect(sent(`PUT ${ROUTES}/writing`)).toEqual([expect.objectContaining({ allow_public: true })])
  })

  it('保存时别的都不能选；没有保存成功的说明原因，框里还是原来的', async () => {
    let fail!: (e: unknown) => void
    on(`PUT ${ROUTES}/chat`, () => new Promise((_, reject) => (fail = reject)))
    await open(ModelsPage)
    await pick('对话助手 首选模型', 'deepseek-chat')
    expect(['对话助手 首选模型', '会话总结 备选模型', '知识库问答 首选模型'].map(off)).toEqual([true, true, true])
    expect((byText('button', '编辑 会话总结') as HTMLButtonElement).disabled).toBe(true)
    fail(new ApiError(400, 'invalid_request', '参数不对', { fields: { primary: 'not_found' } }))
    await shows('模型已经被去掉了，请刷新页面后重新选')
    expect(cells()[0]).toContain('对话助手|qwen-72b单位大模型平台')
    expect(off('会话总结 备选模型')).toBe(false)
  })

  it('提供方改了，这里跟着变', async () => {
    on('PATCH /admin/ai/providers/1', () => provider({ enabled: false, status: 'disabled' }))
    await open(ModelsPage)
    ;(await menuItem('单位大模型平台的更多操作', '停用')).click()
    await settle()
    await click('.el-message-box button', '停用')
    expect(cells()[0]).toContain('对话助手|qwen-72b单位大模型平台 · 已停用，用不上|')
  })

  it('提供方说还有能力在用时，重新取一次，看得到是哪一项；正在保存时不取', async () => {
    const used = (): never => {
      throw new ApiError(409, 'ai_provider_in_use', '还在使用', { features: ['chat'] })
    }
    on('DELETE /admin/ai/providers/3', used)
    on('PATCH /admin/ai/providers/3', used)
    await open(ModelsPage)
    items = [route('chat', { primary: publicModel, updated_at: LATER }), ...items.slice(1)]
    const remove = async (): Promise<void> => {
      ;(await menuItem('DeepSeek的更多操作', '删除')).click()
      await settle()
      await click('.el-message-box button', '删除')
      await shows('“DeepSeek”还在给“对话助手”用，先在“能力路由”里换掉')
    }
    await remove()
    expect(cells()[0]).toContain('对话助手|deepseek-chatDeepSeek')
    items = [route('chat', { fallback: publicModel, updated_at: '2026-12-20T04:00:00Z' }), ...items.slice(1)]
    await click('button', '编辑 DeepSeek')
    await fill('每行一个模型名', 'other')
    await click('.el-drawer button', '保存')
    await shows('去掉的模型还在给“对话助手”用')
    expect(cells()[0]).toContain('对话助手|qwen-72b单位大模型平台 · 内网平台|deepseek-chatDeepSeek')
    await click('.el-drawer button', '取消')
    let done!: (v: unknown) => void
    on(`PUT ${ROUTES}/summary`, () => new Promise((ok) => (done = ok)))
    await pick('会话总结 备选模型', '—')
    items = [route('chat', { updated_at: '2026-12-20T05:00:00Z' }), ...items.slice(1)]
    await remove()
    expect(cells()[0]).toContain('|deepseek-chatDeepSeek')
    done(route('summary', { fallback: nil, updated_at: LATER }))
    await settle()
    expect(cells()[1]).toContain('|—|')
  })
})
