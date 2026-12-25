/**
 * 搜索联调。服务端接着 Elasticsearch；最后一组另起一个没有接搜索服务的 imserver。
 * 每条用例用自己独有的词，搜不到就是真的搜不到；“范围外的人搜不到”都在有权限的人已经搜到以后再断言，不会因为索引还没建好而通过。
 */
import type { ChildProcess } from 'node:child_process'
import { afterAll, beforeAll, describe, expect, inject, it } from 'vitest'
import type { SearchFilesResponse, SearchMessagesResponse } from '@im/protocol'
import { splitHighlight, uuid7 } from '../src/index'
import { ACCOUNTS, DEPTS, failure, Terminal, until } from './harness'
import { addFile, groupSpace, ownSpace, search, searched } from './library'
import { freePort, start, stop, waitReady } from './server'

let jia: Terminal
let yi: Terminal
let bing: Terminal
beforeAll(async () => {
  jia = await (await Terminal.browser()).ready('jia')
  yi = await (await Terminal.desktop()).ready('yi')
  bing = await (await Terminal.browser()).ready('bing')
})
afterAll(async () => {
  for (const t of [jia, yi, bing]) await t?.close()
})

const texts = (r: SearchMessagesResponse): unknown[] => r.items.map((x) => (x.message.content as { text: string }).text)
const hits = (s: string): string[] => splitHighlight(s).flatMap((p) => (p.hit ? [p.text] : []))

const both = ['麒麟项目改到周四', '麒麟项目周三评审']
/** 搜消息的群，最后一组还要用。 */
let conv: number

describe('会话内搜消息', () => {
  let gone: string
  beforeAll(async () => {
    conv = (await jia.client.convs.createGroup({ name: '联调搜索群', user_ids: [ACCOUNTS.yi.id] })).id
    for (const text of ['麒麟项目周三评审', '无关的一句', '麒麟项目改到周四']) await jia.sendText(conv, text)
    gone = await jia.sendText(conv, '麒麟项目发错了')
    await yi.received(conv, gone)
    await jia.received(conv, gone)
  })

  it('接着 Elasticsearch：新的在前，命中的字标出来；撤回后搜不到；后来入群的人搜不到入群以前的，群外的人不能搜', async () => {
    const run = () => yi.client.search.messages({ q: '麒麟项目', conv_id: conv })
    const all = await searched('搜到三条', run, (r) => r.items.length === 3)
    expect(all.degraded ?? false).toBe(false) // 走的是 Elasticsearch
    expect(all.scanned).toBeUndefined()
    expect(texts(all)).toEqual(['麒麟项目发错了', ...both])
    for (const x of all.items) expect(hits(x.highlight).join('')).toBe('麒麟项目')

    await jia.engine.recallMessage(conv, gone)
    expect(texts(await searched('撤回的搜不到', run, (r) => r.items.length === 2))).toEqual(both)

    expect(await failure(search(() => bing.client.search.messages({ q: '麒麟项目', conv_id: conv })))).toMatchObject({ status: 403, code: 'not_member' })
    await jia.client.convs.addMembers(conv, { user_ids: [ACCOUNTS.bing.id] })
    await jia.sendText(conv, '麒麟项目欢迎新人')
    const late = await searched('搜到入群以后的', () => bing.client.search.messages({ q: '麒麟项目' }), (r) => r.items.length > 0) // 全局搜索，同样只有入群以后的
    expect(texts(late)).toEqual(['麒麟项目欢迎新人'])
    expect(late.degraded ?? false).toBe(false)
  })
})

describe('搜文件和公告', () => {
  const inSpaces = (t: Terminal, q: string, space_id?: number) => (): Promise<SearchFilesResponse> => t.client.search.files({ q, scope: 'space', space_id })
  const ids = (r: SearchFilesResponse) => r.items.map((x) => x.entry_id)

  it('文件库：有权限的人按文件名、正文都搜得到，没有权限的人搜不到；改名、换新版本、删除后旧的搜不到，恢复后又有', async () => {
    const { space } = await groupSpace(jia, '联调文件搜索群', [ACCOUNTS.yi.id])
    const file = await addFile(jia, space.id, '玄武方案.txt', '第一稿里写着珊瑚礁')
    const own = await addFile(yi, (await ownSpace(yi)).id, '玄武私人备忘.txt', '只有乙能看')

    const byText = await searched('按正文搜到', inSpaces(jia, '珊瑚礁'), (r) => r.items.length > 0)
    expect(byText.items).toMatchObject([{ entry_id: file.id, space_id: space.id, file: { id: file.file!.id, name: '玄武方案.txt' }, name_highlight: '玄武方案.txt' }])
    expect(byText.items[0]!.content_highlights!.flatMap(hits).join('')).toBe('珊瑚礁')
    expect(ids(await searched('乙搜到两个', inSpaces(yi, '玄武'), (r) => r.items.length === 2)).sort()).toEqual([file.id, own.id].sort())
    // 这时索引里两个都有：甲搜不到乙个人空间里的，丙两个都搜不到，指定空间也不行
    expect(ids(await search(inSpaces(jia, '玄武')))).toEqual([file.id])
    expect(ids(await search(inSpaces(bing, '玄武')))).toEqual([])
    expect(await failure(search(inSpaces(bing, '玄武', space.id)))).toMatchObject({ status: 404, code: 'not_found' })

    await jia.client.spaces.rename(space.id, file.id, '朱雀方案.txt')
    expect(ids(await searched('按新名字搜到', inSpaces(jia, '朱雀'), (r) => r.items.length > 0))).toEqual([file.id])
    expect(ids(await search(inSpaces(jia, '玄武')))).toEqual([])
    await addFile(jia, space.id, '朱雀方案.txt', '第二稿改成了琉璃瓦')
    expect(ids(await searched('按新版本的正文搜到', inSpaces(jia, '琉璃瓦'), (r) => r.items.length > 0))).toEqual([file.id])
    expect(ids(await search(inSpaces(jia, '珊瑚礁')))).toEqual([])
    await jia.client.spaces.remove(space.id, file.id)
    await searched('删除后搜不到', inSpaces(jia, '琉璃瓦'), (r) => r.items.length === 0)
    await jia.client.spaces.restore(space.id, file.id)
    await searched('恢复后又搜到', inSpaces(jia, '琉璃瓦'), (r) => r.items.length === 1)
  })

  it('公告：接收人和发布人搜得到，范围外的人搜不到；草稿搜不到，撤回后搜不到', async () => {
    const { notices } = jia.client
    const draft = await notices.createDraft({ title: '白泽草稿', body_html: '<p>没发布</p>' })
    const { id } = await notices.publish({
      title: '白泽演练安排',
      body_html: '<p>请<strong>白泽</strong>小组集合</p>',
      scope: { kind: 'depts', dept_ids: [DEPTS.one.id] },
      request_id: uuid7(),
    })
    const run = (t: Terminal) => () => t.client.search.notices({ q: '白泽' })
    const found = await searched('乙搜到公告', run(yi), (r) => r.items.length > 0)
    expect(found.items).toMatchObject([{ notice_id: id, title: '白泽演练安排', publisher_id: ACCOUNTS.jia.id }])
    expect(hits(found.items[0]!.title_highlight).join('')).toBe('白泽')
    expect((await search(run(jia))).items.map((n) => n.notice_id)).toEqual([id]) // 只有发布的，没有草稿
    expect((await search(run(bing))).items).toEqual([])

    // 撤回前等卡片到了，撤回后等它也撤了，免得落到后面的用例里
    const cards = async (t: Terminal) => (await search(() => t.client.search.messages({ q: '白泽演练' }))).items.length
    await until('卡片送达', async () => (await cards(yi)) === 1)
    await notices.recall(id)
    for (const t of [yi, jia]) await searched('撤回后搜不到', run(t), (r) => r.items.length === 0)
    await until('卡片撤回', async () => (await cards(yi)) === 0 && (await cards(jia)) === 0)
    await notices.removeDraft(draft.id)
  })
})

describe('没有接搜索服务', () => {
  let server: ChildProcess
  let plain: Terminal // 乙
  // 另起一个 imserver，库和 Redis 是同一份。它会抢走要推送的应用消息，所以只在这一组开着，这一组也不等应用消息
  beforeAll(async () => {
    const port = await freePort()
    server = start('serve', 'serve-plain', { ...inject('serverEnv'), IM_HTTP_ADDR: `127.0.0.1:${port}`, IM_ES_URL: '' })
    await waitReady(port, { 'serve-plain': server })
    plain = await (await Terminal.browser(undefined, port)).ready('yi')
  })
  afterAll(async () => {
    await plain?.close()
    await stop(server)
  })

  it('会话内搜消息：退回 MySQL，结果和标记的写法一样，并说明是退回的', async () => {
    const res = await search(() => plain.client.search.messages({ q: '麒麟项目', conv_id: conv }))
    expect(res.degraded).toBe(true)
    expect(res.scanned).toBeGreaterThanOrEqual(4)
    expect(texts(res)).toEqual(['麒麟项目欢迎新人', ...both]) // 撤回的同样没有
    for (const x of res.items) expect(hits(x.highlight).join('')).toBe('麒麟项目')
  })

  it('文件、公告、不限会话的消息和知识库都说暂不可用，收发消息照常', async () => {
    const { search: s, ai } = plain.client
    const file = await addFile(plain, (await ownSpace(plain)).id, '没有索引.txt', '照样能存')
    const calls: Array<() => Promise<unknown>> = [
      () => s.files({ q: '玄武', scope: 'space' }),
      () => s.files({ q: '玄武', scope: 'chat' }),
      () => s.notices({ q: '白泽' }),
      () => s.messages({ q: '麒麟项目' }),
      () => ai.askKb({ question: '存了什么', file_id: file.file!.id }),
    ]
    for (const call of calls) {
      expect(await failure(search(call))).toMatchObject({ status: 503, code: 'unavailable' })
    }
    const conv = (await plain.client.convs.createGroup({ name: '联调没有搜索', user_ids: [ACCOUNTS.bing.id] })).id
    await plain.received(conv, await plain.sendText(conv, '照样能聊'))
  })
})
