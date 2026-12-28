import type { MonitorDeadTask } from '@im/protocol'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import DeadDialog from '../overview/DeadDialog.vue'
import QueueCard from '../overview/QueueCard.vue'
import ServiceCard from '../overview/ServiceCard.vue'
import { duration } from '../overview/tasks'
import { byText, click, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'
import { ago, now, overview } from './monitor-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const items = (selector: string): string[] => [...document.querySelectorAll(selector)].filter(visible).map((e) => e.textContent!.trim())
const cells = (): string[][] => [...document.querySelectorAll('tbody tr')].map((tr) => [...tr.querySelectorAll('td')].map((td) => td.textContent!.trim()))
const off = (text: string): boolean => (byText('button', text) as HTMLButtonElement).disabled

describe('概览页的后台任务和服务', () => {
  beforeEach(() => {
    reset()
    vi.setSystemTime(now)
  })
  afterEach(() => void vi.useRealTimers())

  it('各队列的积压；有失败的才有“失败的任务”；没有程序在处理时提醒', async () => {
    let asked = 0
    await open(QueueCard, { overview: overview(), onDead: () => asked++ })
    expect(pageText()).toContain('1,206 个没有做完')
    expect(cells()).toEqual([['等待投递', '3', '—', '—', '4 秒', '—'], ['搜索索引', '1,200', '1', '2', '1 小时 2 分钟', '2'], ['文件预览转换', '0', '0', '0', '—', '—']])
    await click('button', '失败的任务')
    expect(asked).toBe(1)
    expect(pageText()).not.toContain('没有程序在处理')
    const v = overview({ outbox: { pending: 0, oldest_seconds: 0 } })
    v.queues = v.queues.map((q) => ({ ...q, ready: 0, unacked: 0, retrying: 0, consumers: 0, dead: 0 }))
    await open(QueueCard, { overview: v })
    expect(pageText()).toContain('现在不知道还有多少没做')
    expect(cells()).toEqual([['等待投递', '0', '—', '—', '—', '—'], ['搜索索引', '—', '—', '—', '1 小时 2 分钟', '—'], ['文件预览转换', '—', '—', '—', '—', '—']])
    expect(pageText()).toContain('没有程序在处理后台任务')
    expect(() => byText('button', '失败的任务')).toThrow()
    await open(QueueCard, { overview: { ...v, outbox: { pending: 12, oldest_seconds: 9 } } })
    expect(pageText()).toContain('12 个没有投递，其余不知道')
    await open(ServiceCard, { overview: { ...v, search: { ...v.search, lag_seconds: 0 } } })
    expect(pageText()).toContain('不知道有没有落后')
    // im-worker 停了、RabbitMQ 正常：积压的数是真的
    await open(QueueCard, { overview: { ...v, queues: v.queues.map((q) => ({ ...q, ready: 5 })) } })
    expect(pageText()).toContain('10 个没有做完')
    await open(QueueCard, { overview: { ...v, queues: v.queues.map((q) => ({ ...q, consumers: 1 })) } })
    expect(pageText()).toContain('都做完了')
    expect([59, 60, 3599, 3600].map(duration)).toEqual(['59 秒', '1 分钟', '59 分钟', '1 小时 0 分钟'])
  })

  it('存储与服务：数据库、缓存、搜索、别的磁盘、备份、证书', async () => {
    const backup = { id: 1, kind: 'scheduled', status: 'succeeded', host: 'server-a', created_at: ago(9), started_at: ago(9), finished_at: ago(8.5), progress: 100, added_bytes: 3.4 * 1024 ** 3, total_bytes: 0, verified: true }
    await open(ServiceCard, { overview: overview({ last_backup: backup }) })
    expect(items('li')).toEqual(['数据库MySQL数据和索引 6 GB正常', '缓存Redis内存 0 B连不上', '搜索Elasticsearch索引 1 GB · 2,817 条 · 落后 1 分钟注意', '磁盘 /已用 85 GB，共 100 GB已用 85%',
      '最近一次备份今天 02:12 · 自动 · 新增 3.4 GB成功 · 已校验', '服务器 HTTPS 证书2026-01-04 到期还有 20 天', '内网根证书2025-12-14 到期已经过期'])
    expect([...document.querySelectorAll('.status-tag')].map((e) => e.className.replace('status-tag is-', ''))).toEqual(['ok', 'bad', 'warn', 'warn', 'ok', 'warn', 'bad'])
    await open(ServiceCard, { overview: overview({ last_backup: { ...backup, status: 'failed', error: '备份目标空间不足' } }) })
    expect(items('li')[4]).toBe('最近一次备份今天 02:12 · 自动 · 备份目标空间不足失败')
    await open(ServiceCard, { overview: overview({ last_backup: { ...backup, status: 'failed', error: undefined }, certs: [{ ...overview().certs[0]!, days_left: 0 }] }) })
    expect(items('li').slice(4)).toEqual(['最近一次备份今天 02:12 · 自动 · 没有说明原因失败', '服务器 HTTPS 证书2026-01-04 到期不到 1 天'])
    await open(ServiceCard, { overview: overview() })
    expect(items('li')[4]).toBe('最近一次备份还没有收到备份记录没有')
  })
})

describe('失败的后台任务', () => {
  const task = (id: number, over: Partial<MonitorDeadTask> = {}): MonitorDeadTask => ({ id, queue: 'im.search.index', task_kind: 'search.index_message', summary: `消息 1101:${id}`, attempts: 5, last_error: 'Elasticsearch 返回 429', first_failed_at: ago(2), dead_at: ago(1), status: 'pending', ...over })
  let changed = 0
  beforeEach(async () => {
    reset()
    vi.setSystemTime(now)
    changed = 0
    on('GET /admin/dead-tasks', () => ({ items: [task(302), task(301, { queue: 'old', attempts: 1 })], pending_by_queue: [{ key: 'im.search.index', count: 1234 }, { key: 'old', count: 1 }] }))
    on('POST /admin/dead-tasks/requeue', () => ({ done: 1, skipped: 1 }))
    on('POST /admin/dead-tasks/discard', () => ({ done: 1234, skipped: 0 }))
    const Host = { components: { DeadDialog }, data: () => ({ shown: false }), methods: { changed: () => changed++ }, template: '<button @click="shown = true">打开</button><DeadDialog v-model="shown" :labels="{ \'im.search.index\': \'搜索索引\' }" @changed="changed" />' }
    await open(Host)
    await click('button', '打开')
  })
  afterEach(() => void vi.useRealTimers())

  it('列出原因；没有勾选时不能操作；重新投递勾选的，说明有几个没有投递', async () => {
    expect(cells().map((r) => r.slice(1))).toEqual([['今天 09:42', '搜索索引', '消息 1101:302', '5 次', 'Elasticsearch 返回 429'], ['今天 09:42', 'old', '消息 1101:301', '1 次', 'Elasticsearch 返回 429']])
    expect([off('重新投递'), off('放弃')]).toEqual([true, true])
    document.querySelector<HTMLElement>('tbody .el-checkbox')!.click()
    await settle()
    expect(pageText()).toContain('对选中的 1 个操作')
    await click('button', '重新投递')
    await shows('已重新投递 1 个，1 个没有投递：已经被处理过，或者原队列已经不用了（只能放弃）')
    expect(sent('POST /admin/dead-tasks/requeue')).toEqual([{ ids: [302] }])
    expect(cells()[0]![3]).toBe('已处理，结果以刷新后为准消息 1101:302')
    expect(changed).toBe(1)
  })

  it('一个都没有投递时用警告，不说成功；失败时留着勾选的', async () => {
    on('POST /admin/dead-tasks/requeue', () => ({ done: 0, skipped: 1 }))
    const boxes = (): HTMLElement[] => [...document.querySelectorAll<HTMLElement>('tbody .el-checkbox')]
    boxes()[1]!.click()
    await settle()
    await click('button', '重新投递')
    await shows('1 个没有投递：已经被处理过，或者原队列已经不用了（只能放弃）')
    expect(document.querySelectorAll('.el-message--warning')).toHaveLength(1)
    expect(document.querySelectorAll('.el-message--success')).toHaveLength(0)
    on('POST /admin/dead-tasks/requeue', () => { throw new Error('断网') })
    boxes()[0]!.click()
    await settle()
    await click('button', '重新投递')
    await shows('操作失败')
    expect(pageText()).toContain('对选中的 1 个操作')
    expect(sent('GET /admin/dead-tasks')).toHaveLength(1)
  })

  it('翻到后面处理：留在这一页，结果写在原来的行上，不能再勾选', async () => {
    on('GET /admin/dead-tasks', ({ cursor }: { cursor?: string }) => ({ items: cursor ? [task(202), task(201)] : [task(302)], next_cursor: cursor ? undefined : 'c1', pending_by_queue: [{ key: 'im.search.index', count: 3 }] }))
    on('POST /admin/dead-tasks/requeue', () => ({ done: 1, skipped: 0 }))
    document.querySelector<HTMLElement>('.el-dialog__headerbtn')!.click()
    // 收起动画播完才算关上，在这之前点“打开”没有用
    await vi.waitFor(() => expect(document.querySelector<HTMLElement>('.el-overlay')!.style.display).toBe('none'))
    await click('button', '打开')
    await click('button', '下一页')
    document.querySelector<HTMLElement>('tbody .el-checkbox')!.click()
    await settle()
    await click('button', '重新投递')
    await shows('已重新投递 1 个')
    expect(pageText()).toContain('第 2 页')
    expect(cells().map((r) => r[3])).toEqual(['已重新投递消息 1101:202', '消息 1101:201'])
    expect([...document.querySelectorAll('tbody input')].map((e) => (e as HTMLInputElement).disabled)).toEqual([true, false])
    expect(off('重新投递')).toBe(true)
    expect(sent('GET /admin/dead-tasks')).toHaveLength(3)
  })

  it('选一个队列一起放弃：先确认，说明后果', async () => {
    expect(document.querySelector('.el-select__selected-item:not(.is-transparent) span')!.textContent).toBe('全部队列')
    document.querySelector<HTMLElement>('.el-select__wrapper')!.click()
    await vi.waitFor(() => byText('.el-select-dropdown__item', '搜索索引（1,234）').click())
    await settle()
    expect(sent('GET /admin/dead-tasks').at(-1)).toEqual({ queue: 'im.search.index', cursor: undefined })
    await click('button', '放弃')
    expect(pageText()).toContain('放弃“搜索索引”的全部 1,234 个任务？')
    expect(sent('POST /admin/dead-tasks/discard')).toHaveLength(0)
    await click('.el-message-box button', '放弃')
    await shows('已放弃 1,234 个')
    expect(sent('POST /admin/dead-tasks/discard')).toEqual([{ queue: 'im.search.index' }])
    expect(sent('GET /admin/dead-tasks')).toHaveLength(3) // 处理整个队列以后重新取
  })
})
