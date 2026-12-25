/** 模型与路由 · 公网大模型卡片：敏感词表。 */
import { ApiError } from '@im/core'
import type { AISensitiveWords } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import PublicCard from '../ai/PublicCard.vue'
import { LATER, onPublic, words } from './ai-data'
import { click, fill, open, pageText, reset, shows, visible } from './fake'
import { calls, on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const WORDS = '/admin/ai/sensitive-words'
const PUT = `PUT ${WORDS}`
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
/** 卡片上“敏感词”一行。 */
const count = (): string => squash([...document.querySelectorAll('.public dt')].find((t) => t.textContent === '敏感词')?.nextElementSibling?.textContent)
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
const dialog = (): boolean => [...document.querySelectorAll('.el-dialog')].some(visible)
const closed = (): Promise<void> => vi.waitFor(() => expect(dialog()).toBe(false))
const text = (): string[] => document.querySelector<HTMLTextAreaElement>('.el-dialog textarea')!.value.split('\n')
const type = (...list: string[]): Promise<void> => fill('补充的词', list.join('\n'))
const show = (): Promise<void> => click('.public button', '查看和补充')
const save = (): Promise<void> => click('.el-dialog button', '保存')

let list: AISensitiveWords
beforeEach(() => {
  reset()
  onPublic()
  list = words()
  on(`GET ${WORDS}`, () => list)
  on(PUT, ({ custom }: { custom: string[] }) => (list = { ...list, custom, updated_at: LATER }))
})

describe('敏感词表', () => {
  it('内置的只能看，补充的一行一个；空行和重复的去掉，保存后卡片跟着变', async () => {
    list = words({ builtin: ['示例甲', '示例乙'] })
    await open(PublicCard, { providers: [] })
    await show()
    expect([...document.querySelectorAll('.el-dialog .words span')].map((w) => w.textContent)).toEqual(['示例甲', '示例乙'])
    expect(squash(document.querySelector('.el-dialog')?.textContent)).toMatch(/内置的词2 个，不能改.*补充的词2 个，最多 1000 个.*上次修改：王强/)
    expect(text()).toEqual(['演练代号', '内部编号'])
    await type('演练代号', '', ' 新词 ', '内部编号', '新词')
    expect(pageText()).toContain('补充的词3 个')
    await save()
    expect([sent(PUT), box()]).toEqual([[{ custom: ['演练代号', '内部编号', '新词'] }], ''])
    await shows('公网敏感词已保存，补充的有 3 个')
    await closed()
    expect(count()).toContain('内置 2 个，补充 3 个')
  })

  it('写在一行里的按逗号、顿号、分号、制表符分开；数字中间的逗号、词里的空格不分', async () => {
    list = words({ custom: [] })
    await open(PublicCard, { providers: [] })
    await show()
    expect(pageText()).toContain('一行一个，用逗号、顿号、分号隔开的也会分成几个；“1,000”这样数字中间的逗号不分。词两边的引号会去掉。')
    await type('示例甲、示例乙，示例丙\t示例丁;示例戊；示例己', '1,000 万,示例 庚,2', '3,号', '、')
    expect(pageText()).toContain('补充的词11 个')
    await save()
    const custom = ['示例甲', '示例乙', '示例丙', '示例丁', '示例戊', '示例己', '1,000 万', '示例 庚', '2', '3', '号']
    expect([sent(PUT), box()]).toEqual([[{ custom }], ''])
    await closed()
    expect(count()).toContain('补充 11 个')
  })

  it('词两头的引号去掉，只有一头有的也去掉，中间的不动；以前带着引号存的，打开后保存就去掉，不用确认删除', async () => {
    list = words({ custom: ['“旧代号”'] })
    await open(PublicCard, { providers: [] })
    await show()
    await type('“旧代号”', '“示例甲”、“示例乙”', '"示例丙', '示例丁"', '「示例戊」；『 示例己 』', '＂示例庚＂', '示例“辛”号', '“”', '《示例壬》')
    expect(pageText()).toContain('补充的词10 个')
    await save()
    expect([sent(PUT), box()]).toEqual([[{ custom: ['旧代号', '示例甲', '示例乙', '示例丙', '示例丁', '示例戊', '示例己', '示例庚', '示例“辛”号', '《示例壬》'] }], ''])
  })

  it('以前连成一个词存下来的，打开后保存就分开；含有它的内容照样拦，不用确认删除', async () => {
    list = words({ custom: ['示例甲、示例乙', '内部编号'] })
    await open(PublicCard, { providers: [] })
    await show()
    await save()
    expect([sent(PUT), box()]).toEqual([[{ custom: ['内部编号', '示例甲', '示例乙'] }], ''])
    await closed()
    await show()
    await type('示例甲', '示例乙')
    await save()
    expect(box()).toContain('删除 1 个敏感词？“内部编号”保存以后')
  })

  it('没有改动的不提交；内置的是空的写明由谁提供', async () => {
    await open(PublicCard, { providers: [] })
    await show()
    expect(pageText()).toContain('由保密部门提供，现在是空的')
    await type('内部编号', '演练代号')
    await save()
    await closed()
    expect(sent(PUT)).toEqual([])
  })

  it('删掉词要先确认，写明是哪些；取消时什么都不丢', async () => {
    list = words({ custom: ['一', '二', '三', '四', '五', '六', '七'] })
    await open(PublicCard, { providers: [] })
    await show()
    await type('七', '新词')
    await save()
    expect(box()).toMatch(/^修改公网敏感词删除 6 个敏感词？“一”“二”“三”“四”“五”等保存以后，含有这些词的内容可以发往公网模型/)
    await click('.el-message-box button', '取消')
    expect([sent(PUT), text()]).toEqual([[], ['七', '新词']])
    await type('二', '三', '四', '五', '六', '七')
    await save()
    expect(box()).toContain('删除 1 个敏感词？“一”保存以后')
    await click('.el-message-box button', '保存')
    expect(sent(PUT)).toEqual([{ custom: ['二', '三', '四', '五', '六', '七'] }])
    await closed()
  })

  it('别人刚加的不丢，刚删的不加回去', async () => {
    await open(PublicCard, { providers: [] })
    await show()
    await type('演练代号', '内部编号', '我加的')
    list = words({ custom: ['内部编号', '别人加的'], updated_at: LATER })
    await save()
    expect([sent(PUT), box()]).toEqual([[{ custom: ['内部编号', '别人加的', '我加的'] }], ''])
    await closed()
    // 自己没有改动时，也换成最新的
    await show()
    list = words({ custom: ['内部编号'] })
    await save()
    await closed()
    expect(count()).toContain('补充 1 个')
    expect(sent(PUT)).toHaveLength(1)
  })

  it('确认框开着时别人改过，点了“保存”也不提交，换成最新的再核对', async () => {
    await open(PublicCard, { providers: [] })
    await show()
    await type('演练代号', '我加的')
    await save()
    list = words({ custom: ['演练代号', '内部编号', '别人加的'], updated_at: LATER })
    await click('.el-message-box button', '保存')
    await shows('公网敏感词刚被别人改过，已换成最新的，你的修改都还在，请核对后再保存')
    expect([sent(PUT), text()]).toEqual([[], ['演练代号', '别人加的', '我加的']])
    await save()
    await click('.el-message-box button', '保存')
    expect(sent(PUT)).toEqual([{ custom: ['演练代号', '别人加的', '我加的'] }])
  })

  it('太多、太长的先指出来；接口说不行的写在下面，改了再存就没有了', async () => {
    await open(PublicCard, { providers: [] })
    await show()
    await type(...Array.from({ length: 1001 }, (_, i) => `词${i}`))
    await save()
    expect(pageText()).toContain('最多 1000 个，现在有 1001 个')
    await type('演练代号', '内部编号', '长'.repeat(33))
    await save()
    expect(pageText()).toContain('“长长长长长长长长长长长长…”超过 32 个字')
    expect(calls.filter((c) => c.path === WORDS)).toHaveLength(2)
    on(PUT, () => {
      throw new ApiError(400, 'invalid_request', '参数不对', { fields: { custom: 'public_enabled' } })
    })
    await type('')
    await save()
    await click('.el-message-box button', '保存')
    await shows('公网大模型开着，不能清空词表；要清空先关闭公网')
    expect([dialog(), document.querySelectorAll('.el-message').length]).toEqual([true, 0])
    on(PUT, () => {
      throw new ApiError(500, 'internal', '服务器内部错误')
    })
    await type('演练代号', '内部编号', '\u{20000}'.repeat(32))
    await save()
    await shows('服务器内部错误')
    expect([dialog(), document.querySelector('.el-dialog .bad')]).toEqual([true, null])
  })
})
