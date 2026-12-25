/** 模型与路由 · 模型提供方：添加和编辑。 */
import { ApiError } from '@im/core'
import type { AIProvider, AIProviderCreateRequest, AIProviderUpdateRequest } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ModelsPage from '../ai/ModelsPage.vue'
import { provider, publicProvider } from './ai-data'
import { byText, click, fill, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const LIST = '/admin/ai/providers'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
const drawer = (): boolean => [...document.querySelectorAll('.el-drawer')].some(visible)
const value = (label: string): string => (byText('input', label) as HTMLInputElement).value
const textarea = (): HTMLTextAreaElement => document.querySelector<HTMLTextAreaElement>('.el-drawer textarea:not([aria-hidden])')!

let items: AIProvider[]
beforeEach(() => {
  reset()
  items = [provider(), publicProvider()]
  on(`GET ${LIST}`, () => ({ items }))
  for (const id of [1, 3]) on(`PATCH ${LIST}/${id}`, (req: AIProviderUpdateRequest) => ({ ...items.find((p) => p.id === id)!, ...req }))
})

describe('添加', () => {
  it('内网的直接添加；没有填的先指出来，密钥没有填就不带', async () => {
    on(`POST ${LIST}`, (req: AIProviderCreateRequest) => provider(req))
    await open(ModelsPage)
    await click('button', '添加提供方')
    await click('.el-drawer button', '添加')
    for (const text of ['请填写名称', '请填写接口地址', '请填写可用模型']) await shows(text)
    expect(sent(`POST ${LIST}`)).toHaveLength(0)
    await fill('例如：单位大模型平台', ' 新平台 ')
    await fill('例如：https://模型平台的地址/v1', 'http://new.example/v1')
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
    await fill('例如：单位大模型平台', '公网甲')
    await fill('例如：https://模型平台的地址/v1', 'https://a.example/v1')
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
    await fill('例如：单位大模型平台', '乙')
    await fill('例如：https://模型平台的地址/v1', 'http://b.example/v1')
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
    await fill('例如：单位大模型平台', '甲')
    await fill('例如：https://模型平台的地址/v1', 'https://8.8.8.8/v1')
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

  it('换了地址要重填密钥；勾选清除就传空的；没有改动时不提交', async () => {
    const wrong = [new ApiError(400, 'invalid_request', '要重新填写密钥', { fields: { api_key: 'required' } })]
    on(`PATCH ${LIST}/1`, (req: AIProviderUpdateRequest) => {
      if (wrong.length) throw wrong.pop()
      return provider(req as Partial<AIProvider>)
    })
    await open(ModelsPage)
    await click('button', '编辑 单位大模型平台')
    await fill('例如：https://模型平台的地址/v1', 'https://other.example/v1')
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

  it('打开时已经被别人删掉的说一声', async () => {
    await open(ModelsPage)
    items = []
    await click('button', '编辑 单位大模型平台')
    await shows('这个提供方已经被别人删除')
    expect(drawer()).toBe(false)
  })
})
