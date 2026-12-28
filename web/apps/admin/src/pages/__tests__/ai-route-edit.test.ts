/** 模型与路由 · 能力路由的编辑抽屉：用户可选的模型、公网开放范围和确认。 */
import { ApiError } from '@im/core'
import type { AIRoute, AIRouteUpdateRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ModelsPage from '../ai/ModelsPage.vue'
import { FOUR, LATER, model, nil, onPublic, provider, publicModel, publicProvider, route } from './ai-data'
import { DEPTS, byText, click, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const ROUTES = '/admin/ai/routes'
const PUT = `PUT ${ROUTES}/chat`
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
const drawer = (): boolean => [...document.querySelectorAll('.el-drawer')].some(visible)
const closed = (): Promise<void> => vi.waitFor(() => expect(drawer()).toBe(false))
const tags = (): string[] => [...document.querySelectorAll('.el-drawer .el-tag')].map((t) => squash(t.textContent))
const pressed = (): string => squash(document.querySelector('.el-drawer .seg [aria-pressed="true"]')?.textContent)
const save = (): Promise<void> => click('.el-drawer button', '保存')
const edit = (name = '对话助手'): Promise<void> => click('button', `编辑 ${name}`)
async function flip(): Promise<void> {
  byText('input', '允许公网模型').click()
  await settle()
}
async function pick(option: string): Promise<void> {
  if (![...document.querySelectorAll('.el-select-dropdown__item')].some((o) => visible(o) && o.textContent!.includes('（首选，不勾也能选）'))) byText('input', '用户可选的模型').closest<HTMLElement>('.el-select__wrapper')!.click()
  await settle()
  await click('.el-select-dropdown__item', option)
}
async function pickDept(name: string): Promise<void> {
  await click('input', '开放的部门')
  await click('.el-tree-node__content', name)
}

let items: AIRoute[]
/** 照接口那样：新开放了公网又没有确认的不保存，说明新开放了什么。 */
function put(req: AIRouteUpdateRequest): AIRoute {
  const old = items[0]!
  const ids = req.public_dept_ids ?? []
  const opening = { allow_public: !old.allow_public && req.allow_public, scope_all: old.public_scope !== 'all' && req.public_scope === 'all', added_dept_ids: ids.filter((id) => !old.public_depts.some((d) => d.id === id)) }
  if (!req.confirm_public && (opening.allow_public || opening.scope_all || opening.added_dept_ids.length)) throw new ApiError(400, 'ai_public_confirm_required', '请确认后再保存', opening)
  items[0] = route('chat', {
    selectable_models: (req.selectable_models ?? []).map((m) => (m.provider_id === 3 ? publicModel : model(m.model))),
    allow_public: req.allow_public, public_scope: req.public_scope!, public_depts: ids.map((id) => ({ id, name: DEPTS.find((d) => d.id === id)!.name })), updated_at: LATER,
  })
  return items[0]
}
/** 整份提交的内容里不变的部分。 */
const KEPT = { primary: { provider_id: 1, model: 'qwen-72b' }, fallback: { provider_id: 1, model: 'qwen-32b' } }
const IT = [{ id: 3, name: '信息技术部' }]

beforeEach(() => {
  reset()
  onPublic()
  items = FOUR.map((f) => route(f))
  on('GET /admin/ai/providers', () => ({ items: [provider(), publicProvider()] }))
  on('GET /admin/depts', () => ({ items: DEPTS }))
  on(`GET ${ROUTES}`, () => ({ items: [...items] }))
  on(PUT, put)
})

describe('用户可选的模型', () => {
  it('首选不勾也能选，勾了照样保存；公网的不用确认；保存后列表跟着变', async () => {
    await open(ModelsPage)
    await edit()
    expect(document.querySelector('.el-drawer .seg')).toBeNull()
    await pick('qwen-32b')
    await pick('qwen-72b（首选，不勾也能选）')
    await pick('deepseek-chat')
    expect(tags()).toEqual(['qwen-32b（单位大模型平台）', 'qwen-72b（单位大模型平台）', 'deepseek-chat（DeepSeek）'])
    await save()
    expect(sent(PUT)).toEqual([{ ...KEPT, selectable_models: [{ provider_id: 1, model: 'qwen-32b' }, { provider_id: 1, model: 'qwen-72b' }, { provider_id: 3, model: 'deepseek-chat' }], allow_public: false, public_scope: 'depts', public_dept_ids: [] }])
    await shows('“对话助手”已保存')
    await closed()
    expect(squash(document.querySelector('.routes tbody tr')!.textContent)).toContain('qwen-32b（单位大模型平台）、qwen-72b（单位大模型平台）、deepseek-chat（DeepSeek）')
  })

  it('最多 10 个', async () => {
    on('GET /admin/ai/providers', () => ({ items: [provider({ models: ['qwen-72b', ...'abcdefghijk'] })] }))
    items[0] = route('chat', { selectable_models: [...'abcdefghi'].map((m) => model(m)) })
    await open(ModelsPage)
    await edit()
    await pick('j')
    expect(tags()).toHaveLength(10)
    expect(byText('.el-select-dropdown__item', 'k').classList.contains('is-disabled')).toBe(true)
  })

  it('总结和写作不能由提问的人选：没有勾过的不显示，勾过的只能去掉', async () => {
    const WRITING = `PUT ${ROUTES}/writing`
    items[2] = route('writing', { selectable_models: [model('qwen-32b'), publicModel] })
    on(WRITING, () => (items[2] = route('writing', { updated_at: LATER })))
    await open(ModelsPage)
    await edit('会话总结')
    await shows('现在只有对话助手和知识库问答能由提问的人选模型，这项能力都用首选模型')
    expect(() => byText('input', '用户可选的模型')).toThrow()
    await click('.el-drawer button', '取消')
    await closed()
    await edit('写作辅助')
    await shows('这里勾的不起作用，可以去掉')
    byText('input', '用户可选的模型').closest<HTMLElement>('.el-select__wrapper')!.click()
    await settle()
    expect(byText('.el-select-dropdown__item', 'qwen-72b').classList.contains('is-disabled')).toBe(true)
    await click('.el-select-dropdown__item', 'qwen-32b')
    await click('.el-select-dropdown__item', 'deepseek-chat')
    expect(byText('input', '用户可选的模型')).toBeTruthy() // 去完了也不会马上消失
    await save()
    expect(sent(WRITING)).toEqual([{ ...KEPT, selectable_models: [], allow_public: false, public_scope: 'depts', public_dept_ids: [] }])
  })

  it('没有改动时不提交；没有首选的不能编辑', async () => {
    items[3] = route('kb', { primary: nil, fallback: nil })
    await open(ModelsPage)
    const kb = byText('button', '编辑 知识库问答') as HTMLButtonElement
    expect([kb.disabled, kb.title]).toEqual([true, '先选首选模型'])
    await edit()
    await save()
    await closed()
    expect(sent(PUT)).toEqual([])
  })
})

describe('公网开放范围', () => {
  it('打开以后选部门；确认了才带上确认重发，取消时改动还在', async () => {
    await open(ModelsPage)
    await edit()
    await flip()
    expect(pressed()).toBe('指定部门')
    await pickDept('信息技术部')
    await save()
    expect(box()).toContain('“对话助手”开放使用公网模型？开放给：信息技术部（含下级部门）')
    expect(box()).toContain('脱敏后会发往公网模型，发出的内容全文留存')
    await click('.el-message-box button', '取消')
    expect(sent(PUT)).toHaveLength(1)
    expect([drawer(), tags()]).toEqual([true, ['信息技术部']])
    await save()
    await click('.el-message-box button', '开放')
    const body = { ...KEPT, selectable_models: [], allow_public: true, public_scope: 'depts', public_dept_ids: [3] }
    expect(sent(PUT)).toEqual([body, body, { ...body, confirm_public: true }])
    await closed()
  })

  it('改成全员、增加部门、没有选部门，各写明开放给谁；缩小和关闭不用确认', async () => {
    items[0] = route('chat', { allow_public: true, public_depts: IT })
    await open(ModelsPage)
    await edit()
    await pickDept('综合办公室')
    await save()
    expect(box()).toContain('新开放给：综合办公室（含下级部门）')
    await click('.el-message-box button', '取消')
    await click('.el-drawer button', '全员')
    expect(document.querySelector('[aria-label="开放的部门"]')).toBeNull()
    await save()
    expect(box()).toContain('开放给：全员')
    await click('.el-message-box button', '开放')
    // 部门没有显示，照原来的提交
    expect(sent(PUT).at(-1)).toMatchObject({ public_scope: 'all', public_dept_ids: [3], confirm_public: true })
    await closed()
    await edit()
    await click('.el-drawer button', '指定部门')
    await save()
    await closed()
    expect(sent(PUT).at(-1)).toMatchObject({ public_scope: 'depts', public_dept_ids: [3] })
    await edit()
    await click('.el-drawer button', '全员')
    await flip()
    await save()
    await closed()
    // 关着时看不见范围，照原来的提交
    expect(sent(PUT).at(-1)).toEqual({ ...KEPT, selectable_models: [], allow_public: false, public_scope: 'depts', public_dept_ids: [3] })
    // 重新打开时，写的是原来就选着的部门
    await edit()
    await flip()
    await save()
    expect(box()).toContain('？开放给：信息技术部（含下级部门）')
    await click('.el-message-box button', '取消')
    // 选了部门又关掉：等于没有改
    const before = sent(PUT).length
    await pickDept('综合办公室')
    await flip()
    await save()
    await closed()
    expect(sent(PUT)).toHaveLength(before)
    await edit()
    await flip()
    await pickDept('信息技术部')
    await save()
    expect(box()).toContain('开放给：还没有选部门，先不对任何人开放')
  })

  it('从全员改成指定部门是收紧：写明只剩下哪些部门、其他人不能再用', async () => {
    items[0] = route('chat', { allow_public: true, public_scope: 'all', public_depts: IT })
    await open(ModelsPage)
    await edit()
    await click('.el-drawer button', '指定部门')
    await pickDept('综合办公室')
    await save()
    expect(box()).toMatch(/^缩小开放范围“对话助手”只对选中的部门开放公网模型？只开放给：信息技术部、综合办公室（含下级部门）现在对全员开放，保存后其他人不能再用公网模型。/)
    expect(box()).not.toContain('新开放')
    await click('.el-message-box button', '保存')
    expect(sent(PUT).at(-1)).toMatchObject({ public_scope: 'depts', public_dept_ids: [3, 4], confirm_public: true })
    await closed()
  })

  it('从上级改成它的下级部门是收紧；新开放的只列原来不包含的；本来就包含的写明没有变化', async () => {
    const start = async (...depts: typeof IT): Promise<void> => {
      items[0] = route('chat', { allow_public: true, public_depts: depts })
      await edit()
    }
    const cancel = async (): Promise<void> => {
      await click('.el-message-box button', '取消')
      await click('.el-drawer button', '取消')
      await closed()
    }
    await open(ModelsPage)
    await start(...IT)
    await pickDept('信息技术部')
    await click('.el-tree-node__content', '运维组')
    await save()
    expect(box()).toMatch(/^缩小开放范围“对话助手”只对选中的部门开放公网模型？只开放给：信息技术部 \/ 运维组（含下级部门）现在对信息技术部（含下级部门）开放，保存后其他人不能再用公网模型。/)
    // 再加上原来不包含的：只有它是新开放的
    await click('.el-message-box button', '取消')
    await pickDept('综合办公室')
    await save()
    expect(box()).toContain('？新开放给：综合办公室（含下级部门）')
    await cancel()
    // 信息技术部还在，再选它的下级：谁能用没有变化
    await start(...IT)
    await pickDept('运维组')
    await save()
    expect(box()).toMatch(/^调整开放范围调整“对话助手”开放公网模型的部门？开放给：信息技术部、信息技术部 \/ 运维组（含下级部门）新选的部门本来就包含在内，保存后谁能用没有变化。/)
    expect(box()).not.toContain('其他人')
    await cancel()
    // 从下级改成上级、改成平级的是新开放
    await start({ id: 32, name: '运维组' })
    await pickDept('运维组')
    await click('.el-tree-node__content', '网络与安全组')
    await save()
    expect(box()).toContain('？新开放给：信息技术部 / 网络与安全组（含下级部门）')
    await click('.el-message-box button', '取消')
    await pickDept('信息技术部')
    await save()
    expect(box()).toContain('？新开放给：信息技术部 / 网络与安全组、信息技术部（含下级部门）')
    await click('.el-message-box button', '开放')
    expect(sent(PUT).at(-1)).toMatchObject({ public_dept_ids: [33, 3], confirm_public: true })
    await closed()
  })

  it('原来存的是全员、公网关着的，重新打开时写明开放给全员', async () => {
    items[0] = route('chat', { public_scope: 'all', public_depts: IT })
    await open(ModelsPage)
    await edit()
    await flip()
    await save()
    expect(box()).toContain('开放给：全员')
    // 重新打开时只改成指定部门，不是收紧
    await click('.el-message-box button', '取消')
    await click('.el-drawer button', '指定部门')
    await save()
    expect(box()).toContain('？开放给：信息技术部（含下级部门）')
  })

  it('同名的部门写上级，分得出是哪一个', async () => {
    on('GET /admin/depts', () => ({ items: [...DEPTS, { ...DEPTS[3]!, id: 41, parent_id: 3, name: '综合组' }, { ...DEPTS[3]!, id: 42, parent_id: 4, name: '综合组' }] }))
    items[0] = route('chat', { allow_public: true })
    await open(ModelsPage)
    await edit()
    await click('input', '开放的部门')
    document.querySelector<HTMLElement>('.el-tree-node[data-key="42"] .el-tree-node__content')!.click()
    await settle()
    await save()
    expect(box()).toContain('新开放给：综合办公室 / 综合组（含下级部门）')
  })

  it('部门去掉又选回来，只是先后不同的不提交', async () => {
    items[0] = route('chat', { allow_public: true, public_depts: [...IT, { id: 4, name: '综合办公室' }] })
    await open(ModelsPage)
    await edit()
    await pickDept('信息技术部')
    await click('.el-tree-node__content', '信息技术部')
    expect(tags()).toEqual(['综合办公室', '信息技术部'])
    await save()
    await closed()
    expect(sent(PUT)).toEqual([])
  })
})

describe('别人也在改', () => {
  it('打开时取最新的；保存前发现别人改过就停下，自己改的留着，核对后再保存', async () => {
    await open(ModelsPage)
    items[0] = route('chat', { selectable_models: [publicModel], updated_at: '2026-12-20T02:30:00Z' })
    await edit()
    expect(tags()).toEqual(['deepseek-chat（DeepSeek）'])
    await pick('qwen-32b')
    items[0] = route('chat', { primary: publicModel, selectable_models: [publicModel], updated_at: LATER })
    await save()
    await shows('“对话助手”刚被别人改过，已换成最新的，你的修改都还在，请核对后再保存')
    expect(sent(PUT)).toEqual([])
    await save()
    expect(sent(PUT)).toEqual([expect.objectContaining({ primary: { provider_id: 3, model: 'deepseek-chat' }, selectable_models: [{ provider_id: 3, model: 'deepseek-chat' }, { provider_id: 1, model: 'qwen-32b' }] })])
  })

  it('改了同一项的换成最新的，写明是哪一项', async () => {
    await open(ModelsPage)
    await edit()
    await pick('qwen-32b')
    items[0] = route('chat', { selectable_models: [publicModel], updated_at: LATER })
    await save()
    await shows('“对话助手”刚被别人改过：“用户可选的模型”已换成最新的，你在这一项的修改没有保留，请核对后重新修改')
    expect(tags()).toEqual(['deepseek-chat（DeepSeek）'])
  })

  it('选着的部门被删除时更新时间不变，也要停下来说明，不能当成没有改动', async () => {
    const both = [...IT, { id: 4, name: '综合办公室' }]
    items[0] = route('chat', { allow_public: true, public_depts: both })
    await open(ModelsPage)
    await edit()
    await pickDept('信息技术部')
    items[0] = route('chat', { allow_public: true, public_depts: IT })
    await save()
    await shows('“对话助手”刚被别人改过：“开放的部门”已换成最新的，你在这一项的修改没有保留，请核对后重新修改')
    expect([drawer(), tags(), sent(PUT)]).toEqual([true, ['信息技术部'], []])
    // 同时改了模型的，模型还在
    items[0] = route('chat', { allow_public: true, public_depts: both, updated_at: LATER })
    await save()
    await pickDept('信息技术部')
    await pick('qwen-32b')
    items[0] = route('chat', { allow_public: true, public_depts: IT, updated_at: LATER })
    await save()
    await shows('其他修改还在，请核对后再保存')
    expect([tags(), sent(PUT)]).toEqual([['qwen-32b（单位大模型平台）', '信息技术部'], []])
    await save()
    expect(sent(PUT)).toEqual([expect.objectContaining({ public_dept_ids: [3], selectable_models: [{ provider_id: 1, model: 'qwen-32b' }] })])
  })

  it('别人刚加的模型写得出名称，去掉了还能选回来', async () => {
    await open(ModelsPage)
    const fresh = [model('big-x', { provider_id: 5, provider_name: '备用平台' }), model('new-m')]
    items[0] = route('chat', { selectable_models: fresh, updated_at: LATER })
    await edit()
    expect(tags()).toEqual(['big-x（备用平台）', 'new-m（单位大模型平台）'])
    await pick('big-x')
    expect(tags()).toEqual(['new-m（单位大模型平台）'])
    const titles = [...document.querySelectorAll('.el-select-group__title')].filter(visible).map((t) => squash(t.textContent))
    expect(titles).toEqual(['单位大模型平台（内网平台）', 'DeepSeek（第三方公网）', '备用平台（内网平台）'])
    await click('.el-select-dropdown__item', 'big-x')
    expect(tags()).toEqual(['new-m（单位大模型平台）', 'big-x（备用平台）'])
  })

  it('确认框开着时别人改过，点了“开放”也不提交', async () => {
    await open(ModelsPage)
    await edit()
    await flip()
    await click('.el-drawer button', '全员')
    await save()
    items[0] = route('chat', { selectable_models: [publicModel], updated_at: LATER })
    await click('.el-message-box button', '开放')
    await shows('“对话助手”刚被别人改过')
    expect(sent(PUT)).toHaveLength(1)
    expect([drawer(), pressed(), tags()]).toEqual([true, '全员', ['deepseek-chat（DeepSeek）']])
  })

  it('双击保存只算一下', async () => {
    await open(ModelsPage)
    await edit()
    byText('.el-drawer button', '保存').dispatchEvent(new MouseEvent('click', { detail: 2, bubbles: true }))
    await settle()
    expect(drawer()).toBe(true)
  })
})

describe('没有取到、没有保存成功', () => {
  it('取到最新的以前锁着；晚到的不要；没取到就关掉，能重新打开', async () => {
    await open(ModelsPage)
    const waiting: Array<{ ok: (v: unknown) => void; fail: (e: unknown) => void }> = []
    on(`GET ${ROUTES}`, () => new Promise((ok, fail) => waiting.push({ ok, fail })))
    await edit()
    const form = (): Element => document.querySelector('.el-drawer .el-form')!
    expect([form().hasAttribute('inert'), !!form().querySelector('.el-loading-mask'), (byText('.el-drawer button', '保存') as HTMLButtonElement).disabled]).toEqual([true, true, true])
    await click('.el-drawer button', '取消')
    await closed()
    await edit('会话总结')
    waiting[0]!.ok({ items: [route('chat', { selectable_models: [publicModel] })] })
    await settle()
    expect([squash([...document.querySelectorAll('.el-drawer__title')].filter(visible).at(-1)!.textContent), tags(), form().hasAttribute('inert')]).toEqual(['编辑“会话总结”', [], true])
    waiting[1]!.fail(new ApiError(503, 'unavailable', '服务暂时不可用'))
    await shows('服务暂时不可用')
    await closed()
    on(`GET ${ROUTES}`, () => ({ items }))
    await edit('会话总结')
    expect([drawer(), form().hasAttribute('inert')]).toEqual([true, false])
  })

  it('关掉以后才失败的不提示', async () => {
    await open(ModelsPage)
    let fail!: (e: unknown) => void
    on(`GET ${ROUTES}`, () => new Promise((_, no) => (fail = no)))
    await edit()
    await click('.el-drawer button', '取消')
    fail(new ApiError(503, 'unavailable', '服务暂时不可用'))
    await settle()
    expect(pageText()).not.toContain('服务暂时不可用')
  })

  it('部门没有取到时说一声，别的照样能改，选着的部门写得出名称', async () => {
    on('GET /admin/depts', () => {
      throw new ApiError(500, 'internal', '服务器内部错误')
    })
    items[0] = route('chat', { allow_public: true, public_depts: IT })
    await open(ModelsPage)
    await edit()
    await shows('部门列表没有取到，要选部门请关上重新打开')
    expect(tags()).toEqual(['信息技术部'])
    await pick('qwen-32b')
    await click('.el-drawer button', '全员')
    await save()
    await click('.el-message-box button', '开放')
    await closed()
    expect(sent(PUT).at(-1)).toMatchObject({ public_dept_ids: [3] })
    // 确认框里也写得出名称
    items[0] = route('chat', { public_depts: IT, updated_at: LATER })
    await edit()
    await flip()
    await save()
    expect(box()).toContain('？开放给：信息技术部（含下级部门）')
  })

  it('接口说哪一项不对就写在哪一项下面，别的用提示条说；保存时不能关', async () => {
    const wrong: unknown[] = [
      new ApiError(400, 'invalid_request', '参数不对', { fields: { selectable_models: 'not_found', public_dept_ids: 'not_found' } }),
      new ApiError(400, 'invalid_request', '参数不对', { fields: { primary: 'not_found' } }),
      new ApiError(500, 'internal', '服务器内部错误'),
    ]
    on(PUT, () => {
      throw wrong.shift()
    })
    items[0] = route('chat', { allow_public: true, public_depts: IT })
    await open(ModelsPage)
    await edit()
    await pick('qwen-32b')
    await save()
    await shows('有的模型已经被去掉了，请刷新页面后重新选')
    await shows('有的部门刚被删除，请关上重新打开')
    // 再保存时先去掉上次的说明，哪怕这次因为别人改过而停下
    items[0] = { ...items[0]!, updated_at: LATER }
    await save()
    await vi.waitFor(() => expect(document.querySelector('.el-drawer .el-form-item__error')).toBeNull())
    expect(sent(PUT)).toHaveLength(1)
    await save()
    await vi.waitFor(() => expect(document.querySelector('.el-drawer .el-form-item__error')).toBeNull())
    expect(squash([...document.querySelectorAll('.el-message')].at(-1)!.textContent)).toBe('有的模型已经被去掉了，请刷新页面后重新选')
    await save()
    await shows('服务器内部错误')
    let done!: (v: unknown) => void
    on(PUT, () => new Promise((ok) => (done = ok)))
    await save()
    expect((byText('.el-drawer button', '取消') as HTMLButtonElement).disabled).toBe(true)
    ;[...document.querySelectorAll<HTMLElement>('.el-drawer__close-btn')].filter(visible).at(-1)!.click()
    await settle()
    expect([drawer(), document.querySelector('.el-drawer .el-form')!.hasAttribute('inert')]).toEqual([true, true])
    done(items[0])
    await closed()
  })

  it('只有部门不对时写在下面，不再弹提示；关上重开，上次的说明没有了', async () => {
    on(PUT, () => {
      throw new ApiError(400, 'invalid_request', '参数不对', { fields: { public_dept_ids: 'not_found' } })
    })
    items[0] = route('chat', { allow_public: true, public_depts: IT })
    await open(ModelsPage)
    await edit()
    await pick('qwen-32b')
    await save()
    await shows('有的部门刚被删除，请关上重新打开')
    expect(document.querySelectorAll('.el-message')).toHaveLength(0)
    await click('.el-drawer button', '取消')
    await closed()
    await edit()
    await new Promise((r) => setTimeout(r, 150)) // 错误说明晚 100 毫秒才显示
    expect(document.querySelector('.el-drawer .el-form-item__error')).toBeNull()
  })
})
