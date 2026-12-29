/** 模型与路由 · 模型提供方：添加和编辑。 */
import { ApiError } from '@im/core'
import type { AIProvider, AIProviderCreateRequest, AIProviderUpdateRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ModelsPage from '../ai/ModelsPage.vue'
import { LATER, onPublic, provider, publicProvider } from './ai-data'
import { byText, click, fill, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const LIST = '/admin/ai/providers'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
const drawer = (): boolean => [...document.querySelectorAll('.el-drawer')].some(visible)
const value = (label: string): string => (byText('input', label) as HTMLInputElement).value
const NAME = '例如：单位大模型平台'
const URL = '例如：https://模型平台的地址/v1'
const typed = (placeholder: string): string => document.querySelector<HTMLInputElement>(`.el-drawer input[placeholder="${placeholder}"]`)!.value
const checkbox = (): HTMLElement | null => document.querySelector<HTMLElement>('.el-drawer .el-checkbox')
const form = (): HTMLElement => document.querySelector<HTMLElement>('.el-drawer form')!
const textarea = (): HTMLTextAreaElement => document.querySelector<HTMLTextAreaElement>('.el-drawer textarea:not([aria-hidden])')!

let items: AIProvider[]
beforeEach(() => {
  reset()
  onPublic()
  items = [provider(), publicProvider()]
  on(`GET ${LIST}`, () => ({ items }))
  on('GET /admin/ai/routes', () => ({ items: [] }))
  on('GET /admin/depts', () => ({ items: [] }))
  for (const id of [1, 3]) on(`PATCH ${LIST}/${id}`, (req: AIProviderUpdateRequest) => ({ ...items.find((p) => p.id === id)!, ...req }))
})

describe('添加', () => {
  it('内网的直接添加；没有填的先指出来，密钥没有填就不带', async () => {
    on(`POST ${LIST}`, (req: AIProviderCreateRequest) => provider(req))
    await open(ModelsPage)
    await click('button', '添加提供方')
    expect(form().querySelectorAll('.is-required')).toHaveLength(3)
    expect(form().querySelectorAll('.is-required:not(.asterisk-right)')).toHaveLength(0) // 必填星号和别的表单一样在右边
    await click('.el-drawer button', '添加')
    for (const text of ['请填写名称', '请填写接口地址', '请填写可用模型']) await shows(text)
    expect(sent(`POST ${LIST}`)).toHaveLength(0)
    await fill(NAME, ' 新平台 ')
    await fill(URL, 'http://new.example/v1')
    await fill('每行一个模型名', 'a\n\n b \na')
    await click('.el-drawer button', '添加')
    expect(sent(`POST ${LIST}`)).toEqual([{ name: '新平台', kind: 'intranet', base_url: 'http://new.example/v1', models: ['a', 'b'], max_concurrency: 8, timeout_s: 30, use_proxy: false, enabled: true }])
    expect(sent(`GET ${LIST}`)).toHaveLength(2)
    await vi.waitFor(() => expect(drawer()).toBe(false))
  })

  it('公网的默认不启用；要启用先确认，换回内网时不带代理', async () => {
    on(`POST ${LIST}`, (req: AIProviderCreateRequest) => publicProvider(req))
    await open(ModelsPage)
    await click('button', '添加提供方')
    await fill(NAME, '公网甲')
    await fill(URL, 'https://a.example/v1')
    await fill('每行一个模型名', 'm')
    await fill('密钥', ' sk-1 ')
    await click('.el-drawer button', '第三方公网')
    expect(byText('input', '启用').getAttribute('aria-checked')).toBe('false')
    byText('input', '经单位出网代理').click()
    byText('input', '启用').click()
    await click('.el-drawer button', '添加')
    expect(box()).toContain('启用公网提供方“公网甲”？')
    expect(box()).toContain('接口地址：https://a.example/v1')
    await click('.el-message-box button', '取消')
    expect(sent(`POST ${LIST}`)).toHaveLength(0)
    byText('input', '启用').click()
    await click('.el-drawer button', '添加')
    expect(sent(`POST ${LIST}`)).toEqual([expect.objectContaining({ kind: 'public', use_proxy: true, enabled: false, api_key: 'sk-1' })])
    await vi.waitFor(() => expect(drawer()).toBe(false))
    await click('button', '添加提供方')
    expect(value('密钥')).toBe('')
    await click('.el-drawer button', '第三方公网')
    byText('input', '经单位出网代理').click()
    await settle()
    await click('.el-drawer button', '内网平台')
    await fill(NAME, '乙')
    await fill(URL, 'http://b.example/v1')
    await fill('每行一个模型名', 'm')
    await click('.el-drawer button', '添加')
    expect(sent(`POST ${LIST}`)[1]).toMatchObject({ kind: 'intranet', use_proxy: false, enabled: true })
  })

  it('接口说哪一项不对，就写在哪一项下面', async () => {
    const wrong = [
      new ApiError(400, 'invalid_request', '参数不对', { fields: { base_url: 'public_address', use_proxy: 'proxy_not_set', api_key: 'invalid' } }),
      new ApiError(409, 'conflict', '已经有同名的提供方'),
    ]
    on(`POST ${LIST}`, () => {
      throw wrong.shift()
    })
    await open(ModelsPage)
    await click('button', '添加提供方')
    await fill(NAME, '甲')
    await fill(URL, 'https://8.8.8.8/v1')
    await fill('每行一个模型名', 'm')
    await click('.el-drawer button', '第三方公网')
    await click('.el-drawer button', '添加')
    for (const text of ['不是内网地址；公网的服务要按“第三方公网”添加', '还没有填写出网代理', '只能是英文字母、数字和符号']) await shows(text)
    await click('.el-drawer button', '添加')
    await vi.waitFor(() => expect([...document.querySelectorAll('.el-form-item__error')].map((e) => squash(e.textContent))).toEqual(['已经有同名的提供方']))
    expect(drawer()).toBe(true)
  })
})

describe('编辑', () => {
  it('打开和保存前都取最新的，只提交改过的项', async () => {
    await open(ModelsPage)
    items = [provider({ max_concurrency: 16 }), items[1]!]
    await click('button', '编辑 单位大模型平台')
    expect(value('并发上限')).toBe('16')
    expect(byText('input', '密钥').getAttribute('placeholder')).toBe('已填写 ••••3f9a，不改就留空')
    expect(textarea().value).toBe('qwen-72b\nqwen-32b')
    items = [provider({ max_concurrency: 16, timeout_s: 60 }), items[1]!]
    await fill('并发上限', '20')
    await click('.el-drawer button', '保存')
    expect(sent(`PATCH ${LIST}/1`)).toEqual([{ max_concurrency: 20 }])
  })

  it('别人改了同一项时不提交，换成最新的', async () => {
    await open(ModelsPage)
    await click('button', '编辑 单位大模型平台')
    await fill('并发上限', '20')
    await fill('首字超时', '45')
    items = [provider({ max_concurrency: 10 }), items[1]!]
    await click('.el-drawer button', '保存')
    expect(sent(`PATCH ${LIST}/1`)).toHaveLength(0)
    expect(pageText()).toContain('“并发上限”已换成最新的')
    expect([value('并发上限'), value('首字超时')]).toEqual(['10', '45'])
    await click('.el-drawer button', '保存')
    expect(sent(`PATCH ${LIST}/1`)).toEqual([{ timeout_s: 45 }])
  })

  it('双击保存只算一下：第一下说了别人改过，第二下不会紧跟着提交', async () => {
    await open(ModelsPage)
    await click('button', '编辑 单位大模型平台')
    await fill('并发上限', '20')
    await fill('首字超时', '45')
    items = [provider({ max_concurrency: 10 }), items[1]!]
    const press = async (detail: number): Promise<void> => {
      byText('.el-drawer button', '保存').dispatchEvent(new MouseEvent('click', { detail, bubbles: true }))
      await settle()
    }
    await press(1)
    await press(2)
    expect(sent(`PATCH ${LIST}/1`)).toHaveLength(0)
    await press(1)
    expect(sent(`PATCH ${LIST}/1`)).toEqual([{ timeout_s: 45 }])
  })

  it('换了地址要重填密钥；勾选清除就传空的；没有改动时不提交', async () => {
    const wrong = [new ApiError(400, 'invalid_request', '要重新填写密钥', { fields: { api_key: 'required' } })]
    on(`PATCH ${LIST}/1`, (req: AIProviderUpdateRequest) => {
      if (wrong.length) throw wrong.pop()
      return provider(req as Partial<AIProvider>)
    })
    await open(ModelsPage)
    await click('button', '编辑 单位大模型平台')
    await fill(URL, 'https://other.example/v1')
    await click('.el-drawer button', '保存')
    await shows('地址变了，要重新填写密钥')
    document.querySelector<HTMLElement>('.el-drawer .el-checkbox')!.click()
    await click('.el-drawer button', '保存')
    expect(sent(`PATCH ${LIST}/1`)[1]).toEqual({ base_url: 'https://other.example/v1', api_key: '' })
    await vi.waitFor(() => expect(drawer()).toBe(false))
    await click('button', '编辑 单位大模型平台')
    await click('.el-drawer button', '保存')
    expect(sent(`PATCH ${LIST}/1`)).toHaveLength(2)
  })

  it('去掉还在用的模型时写明是哪几项能力；停用要先确认', async () => {
    on(`PATCH ${LIST}/1`, () => {
      throw new ApiError(409, 'ai_provider_in_use', '还在使用', { features: ['chat', 'kb'] })
    })
    await open(ModelsPage)
    await click('button', '编辑 单位大模型平台')
    await fill('每行一个模型名', 'qwen-32b')
    byText('input', '启用').click()
    await click('.el-drawer button', '保存')
    expect(box()).toContain('停用“单位大模型平台”？')
    await click('.el-message-box button', '停用')
    expect(sent(`PATCH ${LIST}/1`)).toEqual([{ models: ['qwen-32b'], enabled: false }])
    await shows('去掉的模型还在给“对话助手”“知识库问答”用')
  })

  it('别人改过以后，填的密钥、勾的清除都不提交，要重新填', async () => {
    const lost = '密钥没有保存，请核对接口地址后重新填写'
    await open(ModelsPage)
    await click('button', '编辑 单位大模型平台')
    await fill('密钥', 'sk-old-platform')
    items = [provider({ base_url: 'https://new.example/v1', updated_at: LATER }), items[1]!]
    await click('.el-drawer button', '保存')
    await shows(`已换成最新的，请核对。${lost}`)
    expect([typed(URL), value('密钥')]).toEqual(['https://new.example/v1', ''])
    // 两边都换了地址
    await fill(URL, 'https://mine.example/v1')
    await fill('密钥', 'sk-mine')
    items = [provider({ base_url: 'https://newer.example/v1', updated_at: '2026-12-20T04:00:00Z' }), items[1]!]
    await click('.el-drawer button', '保存')
    await shows(`“接口地址”已换成最新的，你在这一项的修改没有保留，请核对后重新修改。${lost}`)
    expect([typed(URL), value('密钥')]).toEqual(['https://newer.example/v1', ''])
    // 勾了清除，而别人已经去掉了密钥
    checkbox()!.click()
    await settle()
    items = [provider({ api_key_set: false, api_key_masked: '', updated_at: '2026-12-20T05:00:00Z' }), items[1]!]
    await click('.el-drawer button', '保存')
    expect(checkbox()).toBeNull()
    expect((byText('input', '密钥') as HTMLInputElement).disabled).toBe(false)
    expect(sent(`PATCH ${LIST}/1`)).toHaveLength(0)
    await fill('密钥', ' sk-new ')
    await click('.el-drawer button', '保存')
    expect(sent(`PATCH ${LIST}/1`)).toEqual([{ api_key: 'sk-new' }])
  })

  it('确认启停时别人改过，就不提交', async () => {
    items = [items[0]!, publicProvider({ enabled: false, status: 'disabled' })]
    await open(ModelsPage)
    await click('button', '编辑 DeepSeek')
    byText('input', '启用').click()
    await click('.el-drawer button', '保存')
    expect(box()).toContain('接口地址：https://public.example/v1')
    items = [items[0]!, { ...items[1]!, base_url: 'https://changed.example/v1', updated_at: LATER }]
    await click('.el-message-box button', '启用')
    await shows('这个提供方刚被别人改过，已换成最新的，你的修改都还在，请核对后再保存')
    expect(sent(`PATCH ${LIST}/3`)).toHaveLength(0)
    expect([typed(URL), byText('input', '启用').getAttribute('aria-checked')]).toEqual(['https://changed.example/v1', 'true'])
    await click('.el-drawer button', '保存')
    expect(box()).toContain('接口地址：https://changed.example/v1')
    await click('.el-message-box button', '启用')
    expect(sent(`PATCH ${LIST}/3`)).toEqual([{ enabled: true }])
  })

  it('打开时先锁着，晚到的结果不换掉后来打开的', async () => {
    const waits: Array<{ ok: () => void; fail: () => void }> = []
    const down = new ApiError(500, 'internal', '服务器内部错误')
    await open(ModelsPage)
    on(`GET ${LIST}`, () => new Promise((r, reject) => waits.push({ ok: () => r({ items }), fail: () => reject(down) })))
    const edit = async (name: string): Promise<void> => click('button', `编辑 ${name}`)
    const cancel = async (): Promise<void> => click('.el-drawer button', '取消')
    await edit('单位大模型平台')
    expect([drawer(), form().hasAttribute('inert'), !!form().querySelector('.el-loading-mask'), (byText('.el-drawer button', '保存') as HTMLButtonElement).disabled]).toEqual([true, true, true, true])
    await cancel()
    await edit('DeepSeek')
    items = [provider({ name: '晚到的' }), publicProvider({ name: 'DeepSeek 2' })]
    waits[0]!.ok()
    await settle()
    expect([typed(NAME), form().hasAttribute('inert')]).toEqual(['DeepSeek', true])
    waits[1]!.ok()
    await settle()
    expect([typed(NAME), form().hasAttribute('inert')]).toEqual(['DeepSeek 2', false])
    await cancel()
    for (const name of ['单位大模型平台', '单位大模型平台', 'DeepSeek']) {
      await edit(name)
      await cancel()
    }
    waits[4]!.fail() // 已经关上了
    await settle()
    await click('button', '添加提供方')
    await fill(NAME, '新平台')
    await fill('密钥', 'sk-new')
    waits[2]!.ok()
    items = []
    waits[3]!.ok()
    await settle()
    expect([drawer(), typed(NAME), value('密钥')]).toEqual([true, '新平台', 'sk-new'])
    expect(pageText()).not.toMatch(/已经被别人删除|服务器内部错误/)
    await cancel()
    await edit('DeepSeek')
    waits[5]!.fail()
    await shows('服务器内部错误')
    expect(drawer()).toBe(false)
  })

  it('保存时锁着、不能关；没有保存成功的写明原因；先填密钥又勾清除的按清除', async () => {
    let fail!: (e: unknown) => void
    on(`PATCH ${LIST}/1`, () => new Promise((_, reject) => (fail = reject)))
    await open(ModelsPage)
    await click('button', '编辑 单位大模型平台')
    expect(byText('input', '密钥').getAttribute('type')).toBe('password')
    await fill('密钥', 'sk-1')
    checkbox()!.click()
    await settle()
    await click('.el-drawer button', '保存')
    expect(sent(`PATCH ${LIST}/1`)).toEqual([{ api_key: '' }])
    document.querySelector<HTMLElement>('.el-drawer__close-btn')!.click()
    await settle()
    expect([drawer(), form().hasAttribute('inert')]).toEqual([true, true])
    fail(new ApiError(500, 'internal', '服务器内部错误'))
    await shows('服务器内部错误')
    expect([drawer(), form().hasAttribute('inert')]).toEqual([true, false])
  })

  it('打开时已经被别人删掉的说一声', async () => {
    await open(ModelsPage)
    items = []
    await click('button', '编辑 单位大模型平台')
    await shows('这个提供方已经被别人删除')
    expect(drawer()).toBe(false)
  })
})
