import type { MonitorBackup, MonitorBackupListResponse } from '@im/protocol'
import { ApiError } from '@im/core'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import BackupPage from '../ops/BackupPage.vue'
import { parseGuide } from '../ops/guide'
import { byText, click, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'
import { ago, cluster, now } from './monitor-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const backup = (id: number, over: Partial<MonitorBackup> = {}): MonitorBackup => ({
  id, kind: 'scheduled', status: 'succeeded', host: 'server-a', created_at: ago(7.7), started_at: ago(7.7), finished_at: ago(7.5), progress: 100, snapshot_id: `snap${id}`, added_bytes: 3.2 * 1024 ** 3, total_bytes: 2 * 1024 ** 4, verified: true, ...over,
})
const GUIDE = '## 从备份恢复\n\n恢复只能在主机上执行。\n\n1. 复制上面的命令。\n2. 登录主机，粘贴执行，按提示输入恢复密钥。\n3. 执行 `imctl search reindex` 重建搜索索引。\n\n注意：会丢失 <b>快照之后</b> 的数据。'
const cells = (): string[][] => [...document.querySelectorAll('tbody tr')].map((tr) => [...tr.querySelectorAll('td')].map((td) => td.textContent!.replace(/\s+/g, ' ').trim()))
/** 打开着的弹窗里的文字。 */
const dialog = (): string => [...document.querySelectorAll<HTMLElement>('.el-dialog')].filter(visible).map((e) => e.textContent!.replace(/\s+/g, ' ').trim()).join('')

describe('集群与备份 · 备份', () => {
  let list: MonitorBackupListResponse
  beforeEach(() => {
    reset()
    vi.setSystemTime(now)
    list = {
      items: [backup(9, { kind: 'manual', status: 'running', progress: 32, phase: '写入文件', finished_at: undefined, added_bytes: 0, verified: false }), backup(8), backup(7, { kind: 'pre_upgrade', status: 'failed', error: '备份目标空间不足', added_bytes: 0, verified: false })],
      next_cursor: 'c1', policy: { times: ['02:00'], keep: 7, target: '备份主机', target_free_bytes: 3 * 1024 ** 4 }, next_run_at: ago(-15.3), restore_guide: GUIDE,
      commands: [{ label: '立即备份', command: 'imctl backup' }],
    }
    on('GET /admin/cluster', () => cluster())
    on('GET /admin/backups', ({ cursor }: { cursor?: string }) => (cursor ? { ...list, items: [backup(1)], next_cursor: undefined } : list))
    on('GET /admin/backups/7', () => backup(7, { status: 'failed', error: '备份目标空间不足', log_tail: '02:00:00 开始\n02:09:00 no space left' }))
  })
  afterEach(() => void vi.useRealTimers())

  it('备份记录和策略：进行中的有进度，失败的写原因；没有立即备份、恢复和保存按钮', async () => {
    await open(BackupPage)
    expect(cells()).toEqual([['今天 03:00', '手动', '—', '进行中32% · 写入文件', '查看日志'], ['今天 03:00', '自动', '3.2 GB', '成功 · 已校验', '怎么恢复 查看日志'], ['今天 03:00', '升级前', '—', '失败备份目标空间不足', '查看日志']])
    expect(document.querySelector('[role=progressbar]')!.getAttribute('aria-valuenow')).toBe('32')
    expect(document.querySelector('dl')!.textContent).toBe('自动备份每天 02:00下一次12-16 02:00保留最近 7 份备份到备份主机剩余空间3 TB')
    expect([...document.querySelectorAll<HTMLElement>('.admin-card button')].map((e) => e.getAttribute('aria-label') ?? e.textContent!.trim())).toEqual(
      ['查看日志', '怎么恢复', '查看日志', '查看日志', '上一页', '下一页', '复制 imctl status', '复制 imctl unlock', '复制 imctl backup'])
    expect(document.querySelectorAll('input, select, textarea')).toHaveLength(0)
  })

  it('第一页跟着刷新；翻到后面时不动，回来再换成新的', async () => {
    await open(BackupPage)
    list = { ...list, items: [backup(9)] }
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.waitFor(() => expect(cells()).toHaveLength(1))
    await click('button', '下一页')
    expect(sent('GET /admin/backups').at(-1)).toEqual({ cursor: 'c1' })
    list = { ...list, items: [backup(10), backup(9)] }
    document.dispatchEvent(new Event('visibilitychange'))
    await settle()
    expect(pageText()).toContain('第 2 页')
    expect(cells()).toHaveLength(1)
    await click('button', '上一页')
    expect(cells()).toHaveLength(2)
  })

  it('只有还留着的几份写怎么恢复：更早的快照已经删了，翻到后面接着数，失败的不算', async () => {
    list = { ...list, items: [backup(9), backup(8, { status: 'failed' }), backup(7)], policy: { ...list.policy!, keep: 3 } }
    on('GET /admin/backups', ({ cursor }: { cursor?: string }) => (cursor ? { ...list, items: [backup(6), backup(5)], next_cursor: undefined } : list))
    await open(BackupPage)
    const last = () => cells().map((c) => c.at(-1))
    expect(last()).toEqual(['怎么恢复 查看日志', '查看日志', '怎么恢复 查看日志'])
    await click('button', '下一页')
    expect(last()).toEqual(['怎么恢复 查看日志', '已过保留份数 查看日志'])
  })

  it('没有配自动备份、没有保留份数：成功的都写怎么恢复，策略写没有设置', async () => {
    list = { ...list, policy: { ...list.policy!, times: [], keep: 0 } }
    await open(BackupPage)
    expect(cells().map((c) => c.at(-1))).toEqual(['查看日志', '怎么恢复 查看日志', '查看日志'])
    expect(document.querySelector('dl')!.textContent).toContain('保留没有设置')
  })

  it('查看日志：打开时才取；取不到时写明', async () => {
    await open(BackupPage)
    document.querySelectorAll<HTMLElement>('tbody tr')[2]!.querySelector<HTMLElement>('button')!.click()
    await shows('02:09:00 no space left')
    expect(dialog()).toContain('今天 03:00 的备份')
    expect(dialog()).toContain('备份目标空间不足')
    on('GET /admin/backups/9', () => { throw new ApiError(404, 'not_found', '备份记录不存在') })
    document.querySelector<HTMLElement>('tbody button')!.click()
    await shows('日志没有取到')
  })

  it('怎么恢复：给出这份备份的命令和步骤，说明里的尖括号照原样显示', async () => {
    await open(BackupPage)
    await click('button', '怎么恢复')
    byText('button', '复制 imctl restore snap8')
    for (const part of ['今天 03:00 的备份自动 · 新增 3.2 GB · 已校验', '恢复只能在主机上执行。', '会丢失 <b>快照之后</b> 的数据', '命令提示找不到快照时，换一份更新的']) expect(dialog()).toContain(part)
    expect([...document.querySelectorAll('.el-dialog p.li')].map((e) => e.textContent)).toEqual(['复制上面的命令。', '登录主机，粘贴执行，按提示输入恢复密钥。', '执行 imctl search reindex 重建搜索索引。'])
    expect(parseGuide('### 小标题\n按 `a` 做').map((b) => [b.kind, b.parts.length])).toEqual([['h', 1], ['p', 3]])
  })

  it('从没有上报过策略、没有备份、没有取到时都写明', async () => {
    list = { items: [], restore_guide: GUIDE, commands: [] }
    await open(BackupPage)
    expect(pageText()).toContain('还没有备份记录')
    expect(pageText()).toContain('还没有收到备份策略')
    let bad = true
    const fail = (got: unknown) => () => {
      if (bad) throw new Error('断网')
      return got
    }
    on('GET /admin/backups', fail(list))
    on('GET /admin/cluster', fail(cluster()))
    await open(BackupPage)
    expect(pageText()).toContain('集群状态和备份记录没有取到')
    bad = false
    await click('button', '重试')
    expect(pageText()).not.toContain('没有取到')
    expect(pageText()).toContain('server-a')
    // 以前取到过的：写明是什么时候的，不再用颜色表示现在的状态
    bad = true
    document.dispatchEvent(new Event('visibilitychange'))
    await shows('最新的集群状态没有取到，下面是今天 10:42 的；最新的备份记录没有取到，下面是今天 10:42 的。过一会儿会自动再取。')
    expect([...document.querySelectorAll('.node, .link, .witness .status-tag, .switch .status-tag')].map((e) => e.className.split(' ')[1])).toEqual(['neutral', 'neutral', 'neutral', 'is-neutral', 'is-neutral'])
    expect(pageText()).toContain('不知道现在能不能切换')
    expect(pageText()).not.toContain('imctl agent')
    on('GET /admin/cluster', () => new Promise(() => undefined))
    await open(BackupPage)
    expect(pageText()).toContain('正在读取…')
  })
})
