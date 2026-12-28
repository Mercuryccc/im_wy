import { ApiError } from '@im/core'
import type { AuditLogEntry, AuditLogQuery } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import OplogPage from '../oplog/OplogPage.vue'
import { detailRows } from '../oplog/detail'
import { blank, toQuery } from '../oplog/logs'
import { byText, choose, click, fill, open, pageText, press, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const log = (id: number, over: Partial<AuditLogEntry> = {}): AuditLogEntry => ({
  id, at: new Date(new Date().getFullYear(), 0, 5, 9, id).toISOString(), actor_role: 'sysadmin', actor_id: 9, actor_name: '王强', action: 'admin.device.kick', action_label: '强制下线', summary: `孙悦 的浏览器终端 ${id}`, ip: '10.10.20.21', ...over,
})
const LOGS = [
  log(4),
  log(3, { actor_role: 'system', actor_id: 0, actor_name: '系统', action: 'sso.session.cleanup', action_label: '清理过期的单点登录会话', summary: '结束已过期的单点登录会话 37 个', ip: undefined }),
  log(2, { actor_role: 'user', actor_id: 0, actor_name: '未登录', action: 'auth.login_failed', action_label: '登录失败', summary: '工号 IT0999 登录失败' }),
]
const asked = (): AuditLogQuery[] => (sent('GET /audit/logs') as AuditLogQuery[]).map((q) => JSON.parse(JSON.stringify(q)) as AuditLogQuery)
const row = (text: string): string => [...document.querySelectorAll('.el-table__row')].find((r) => r.textContent!.includes(text))!.textContent!.replace(/\s+/g, ' ')
const pick = async (label: string, option: string): Promise<void> => {
  byText('input', label).closest<HTMLElement>('.el-select__wrapper')!.click()
  await settle()
  await click('.el-select-dropdown__item', option)
}
const chosen = (label: string): string => byText('input', label).closest('.el-select__wrapper')!.textContent!.trim()

describe('操作日志', () => {
  beforeEach(() => {
    reset()
    on('GET /audit/logs', (q: AuditLogQuery) => (q.cursor ? { items: [log(1)] } : { items: LOGS, next_cursor: 'c2' }))
    on('GET /audit/chain', () => ({ state: 'unknown', latest_id: 0, latest_hash: '', pruned_before_id: 0, latest_anchor: null, anchor_unreadable: false, running: null, history: [] }))
    on('GET /audit/actions', () => ({ items: [
      { action: 'admin.device.kick', label: '强制下线', module: '管理后台' },
      { action: 'admin.user.disable', label: '禁用账号', module: '管理后台' },
      { action: 'auth.login', label: '登录', module: '登录与账号' },
    ] }))
  })

  it('打开就列出最近的日志；只能看，没有修改、删除、导出', async () => {
    await open(OplogPage)
    expect(asked()).toEqual([{ limit: 20 }])
    for (const part of ['操作日志只能追加，不能修改或删除', '你的每一次查询也会记一条']) expect(pageText()).toContain(part)
    expect(row('终端 4')).toMatch(/^ ?01-05 09:04.*王强.*系统管理员.*强制下线.*10\.10\.20\.21/)
    expect(row('会话 37 个')).toMatch(/系统 ?自动任务.*—/)
    expect(row('IT0999')).toContain('未登录')
    expect(new Set([...document.querySelectorAll('.el-table__body button')].map((b) => b.textContent!.trim()))).toEqual(new Set(['查看']))
    for (const word of ['删除', '导出', '修改']) expect(() => byText('button', word)).toThrow()
  })

  it('按账号、操作、关键词组合查：点了“查询”才查；翻页用查询时的条件，改了还没查的不算', async () => {
    on('GET /admin/user-search', () => ({ items: [{ user: { id: 35, display_name: '陈静' }, username: 'IT0035', state: 'disabled', depts: [] }] }))
    await open(OplogPage)
    await choose('账号', '陈', '陈静')
    await pick('操作', '禁用账号')
    await fill('关键词', ' 离职 ')
    expect(asked()).toHaveLength(1)
    await click('button', '查询')
    expect(asked()[1]).toEqual({ actor_id: 35, action: 'admin.user.disable', q: '离职', limit: 20 })
    await fill('关键词', '别的')
    await click('button', '下一页')
    expect(asked()[2]).toEqual({ actor_id: 35, action: 'admin.user.disable', q: '离职', limit: 20, cursor: 'c2' })
    expect(row('终端 1')).toContain('王强')
    await click('button', '重置')
    expect(asked()[3]).toEqual({ limit: 20 })
    expect((byText('input', '关键词') as HTMLInputElement).value).toBe('')
  })

  it('整个模块一起查；自动任务不是人，选了以后账号清空、不能选', async () => {
    on('GET /admin/user-search', () => ({ items: [{ user: { id: 9, display_name: '王强' }, username: 'IT0021', state: 'active', depts: [] }] }))
    await open(OplogPage)
    await choose('账号', '王', '王强')
    await pick('角色', '自动任务')
    await pick('操作', '管理后台：全部')
    expect((byText('input', '账号') as HTMLInputElement).disabled).toBe(true)
    await click('button', '查询')
    expect(asked()[1]).toEqual({ actor_role: 'system', action_prefix: 'admin.', limit: 20 })
  })

  it('只填关键词：写明只查最近 30 天；按回车也能查，输入法选字的回车不算', async () => {
    on('GET /audit/logs', () => ({ items: [] }))
    await open(OplogPage)
    expect(pageText()).toContain('还没有操作日志')
    await fill('关键词', '离职')
    byText('input', '关键词').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', isComposing: true, bubbles: true }))
    await settle()
    expect(asked()).toHaveLength(1)
    byText('input', '关键词').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await settle()
    expect(asked()[1]).toEqual({ q: '离职', limit: 20 })
    expect(pageText()).toContain('最近 30 天没有符合条件的操作日志，要查更早的请选上时间')
    await fill('来源 IP', '10.10.20.21')
    await press('来源 IP', 'Enter')
    expect(pageText()).toContain('没有符合条件的操作日志按时间从新到旧排列')
  })

  it('查询途中再按回车、点“重置”不重复查；按住回车只查一次', async () => {
    await open(OplogPage)
    let give = (): void => {}
    on('GET /audit/logs', () => new Promise((r) => (give = () => r({ items: LOGS }))))
    const enter = (repeat = false): void => void byText('input', '关键词').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', repeat, bubbles: true }))
    enter()
    await settle()
    for (const repeat of [false, true, true]) enter(repeat)
    await click('button', '重置')
    expect(asked()).toHaveLength(2)
    give()
    await settle()
    enter(true)
    await settle()
    expect(asked()).toHaveLength(2)
    await click('button', '重置')
    expect(asked()).toHaveLength(3)
    give()
  })

  it('没有取到：说明原因；操作列表没取到时，点开下拉框再取一次', async () => {
    on('GET /audit/logs', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { ip: 'invalid' } })
    })
    let tries = 0
    on('GET /audit/actions', () => {
      if (!tries++) throw new ApiError(500, 'internal', '服务器出错了')
      return { items: [{ action: 'auth.login', label: '登录', module: '登录与账号' }] }
    })
    await open(OplogPage)
    await shows('来源 IP 要写完整，例如 10.10.20.21')
    expect(pageText()).toContain('操作日志没有取到，请点“查询”重试')
    // 固定有“全部操作”一项，不是灰色的占位字；没取到时另外说明
    expect(chosen('操作')).toBe('全部操作')
    expect(document.querySelector('.el-select-dropdown__item.is-disabled')!.textContent).toBe('操作列表没有取到，请重新点开')
    await pick('操作', '登录')
    expect(tries).toBe(2)
    expect(document.querySelector('.el-select-dropdown__item.is-disabled')).toBeNull()
    await pick('操作', '全部操作')
    await click('button', '查询')
    expect(asked().at(-1)).toEqual({ limit: 20 })
  })

  const look = async (n: number): Promise<void> => {
    document.querySelectorAll<HTMLElement>('.el-table__body button')[n]!.click()
    await shows('日志详情')
  }

  it('详情：时间到秒，写明编号；接着查同一个账号、同一个对象，别的条件清掉', async () => {
    const at = new Date(2026, 11, 15, 10, 52, 7).toISOString()
    on('GET /audit/logs', () => ({ items: [log(4, { at, target: 'user:31', target_label: '孙悦（IT0031）', detail: { user_id: 31, platform: 'web', odd_key: 'x' } })] }))
    await open(OplogPage)
    await fill('关键词', '孙悦')
    await look(0)
    const text = document.querySelector('.el-drawer')!.textContent!.replace(/\s+/g, '')
    for (const part of ['时间2026-12-1510:52:07', '账号王强用户编号9', '操作强制下线admin.device.kick', '对象孙悦（IT0031）user:31', '日志编号4', '终端类型浏览器', 'odd_keyx']) expect(text).toContain(part)
    await click('.el-drawer button', '只看这个对象的记录')
    expect(asked()[1]).toEqual({ target: 'user:31', limit: 20 })
    const tag = document.querySelector<HTMLElement>('.filter-bar .el-tag')!
    expect([tag.textContent!.trim(), tag.title]).toEqual(['孙悦（IT0031） user:31', '孙悦（IT0031） user:31'])
    await look(0)
    await click('.el-drawer button', '只看这个账号的操作')
    expect(asked()[2]).toEqual({ actor_id: 9, limit: 20 })
  })

  it('连着看几条：每次只有这一条自己的内容', async () => {
    on('GET /audit/logs', () => ({ items: [
      log(3, { detail: { name: '网络组', parent_id: 3, changes: { name: ['网络', '网络组'], parent_id: [2, 3] } } }),
      log(2, { target: 'dept:5', detail: { platform: 'web' } }),
      log(1, { detail: {} }),
    ] }))
    await open(OplogPage)
    const shown = (): string[] => [...document.querySelectorAll('.el-drawer dl:nth-of-type(2) > div')].map((d) => d.textContent!.replace(/\s+/g, ''))
    for (const [n, want] of [['名称网络组', '上级编号3', '名称网络→网络组', '上级编号2→3'], ['终端类型浏览器'], []].entries()) {
      await look(n)
      expect(shown()).toEqual(want)
    }
  })

  it('接着查应用、系统、没有登录的人：带上各自的身份；换了身份，应用的编号不能当成人的', async () => {
    on('GET /audit/logs', () => ({ items: [log(3, { actor_role: 'app', actor_id: 9, actor_name: '巡检脚本' }), log(2, { actor_role: 'system', actor_id: 0, actor_name: '系统' }), log(1, { actor_role: 'user', actor_id: 0, actor_name: '未登录' })] }))
    await open(OplogPage)
    for (const n of [2, 1, 0]) {
      await look(n)
      expect(pageText().includes('只看这个对象的记录')).toBe(false)
      await click('.el-drawer button', '只看这个账号的操作')
    }
    expect(asked().slice(1)).toEqual([{ actor_id: 0, limit: 20 }, { actor_role: 'system', limit: 20 }, { actor_id: 9, actor_role: 'app', limit: 20 }])
    await pick('角色', '用户')
    await click('button', '查询')
    expect(asked()[4]).toEqual({ actor_role: 'user', limit: 20 })
  })

  it('详细信息：认得的写中文，改动写成旧值和新值，容量和时间换成看得懂的', () => {
    const at = new Date(2026, 11, 15, 10, 52, 7).toISOString()
    expect(detailRows(undefined)).toEqual([])
    expect(detailRows({ changes: {} })).toEqual([{ key: 'changes', label: '改动', text: '（没有）' }])
    expect(detailRows({
      changes: { recall_window: [300, 120], 'message_retention.enabled': [false, true], extensions: [[], ['exe', 'bat']], phone: ['', '13800000012'] },
      freed_bytes: 3 * 1024 ** 3, locked_until: at, incomplete: true, before: [{ role: 'sysadmin' }, { role: 'dept_admin', dept: { id: 3, name: '信息技术部' } }], other: null,
    }).map((r) => `${r.label}：${r.text}`)).toEqual([
      '撤回时限（秒）：300 → 120', '消息保留期 · 开启：否 → 是', '文件类型名单：（无） → exe、bat', '手机号：（空） → 13800000012',
      '腾出的空间：3 GB', '锁定到：2026-12-15 10:52:07', '没有做完：是', '修改前：角色：系统管理员\n角色：部门管理员；部门：信息技术部（编号 3）', 'other：（空）',
    ])
  })

  it('详细信息：里面再套一层的也写成中文，时间和容量照样换算，每行的键不重复', () => {
    const at = new Date(2026, 11, 16, 4, 30, 2).toISOString()
    const limits = (...max: number[]): unknown => ['windows', 'web', 'mobile'].map((c, i) => ({ class: c, max: max[i] }))
    const lines = (detail: Record<string, unknown>): string[] => {
      const rows = detailRows(detail)
      expect(new Set(rows.map((r) => r.key)).size).toBe(rows.length)
      return rows.map((r) => `${r.label}：${r.text}`)
    }
    expect(lines({ status: 'ok', anchor: { at, log_id: 1200, hash: 'ab' } })).toEqual(['状态：ok', '当天的锚点 · 时间：2026-12-16 04:30:02', '当天的锚点 · 日志编号：1200', '当天的锚点 · 哈希：ab'])
    expect(lines({ host: 'im-1', ok: true, detail: { before: at, deleted: 5, to_id: 9 } })).toEqual(['服务器：im-1', '做完了：是', '清理这以前的：2026-12-16 04:30:02', '删除条数：5', '删到的日志编号：9'])
    expect(lines({ name: '网络组', changes: { name: ['网络', '网络组'], joined_on: ['2024-01-02', '2024-03-01'], 'password.lock_duration': [900, 1800], on_exceed: ['kick_oldest', 'reject'], device_limits: [limits(1, 1, 1), limits(2, 1, 1)], 'password.rules': [[], ['digit']] } })).toEqual([
      '名称：网络组', '名称：网络 → 网络组', '入职日期：2024-01-02 → 2024-03-01', '密码策略 · 锁定时长（秒）：900 → 1800', '超出上限时：同类旧终端自动下线 → 拒绝新登录',
      '终端数上限：Windows 客户端 1、浏览器 1、手机 1 → Windows 客户端 2、浏览器 1、手机 1', '密码策略 · 其他规则：（无） → 含数字',
    ])
    const main = { dept_id: 33, title: '网络工程师', primary: true, sort: 1 }
    expect(lines({ title: '停水通知', changes: { depts: [[main, { dept_id: 3, title: '顾问', sort: 2 }], [main, { dept_id: 4, sort: 2 }]] } })).toEqual(['标题：停水通知',
      '所属部门：原来：\n部门编号：33；职务：网络工程师；主部门：是；排序：1\n部门编号：3；职务：顾问；排序：2\n改为：\n部门编号：33；职务：网络工程师；主部门：是；排序：1\n部门编号：4；排序：2'])
    expect(lines({ depts: [main] })).toEqual(['所属部门：部门编号：33；职务：网络工程师；主部门：是；排序：1'])
    expect(lines({ after: { enabled: true, depts: [{ id: 3, name: '信息技术部' }], hidden_users: [], updated_at: at, more: { used_bytes: 1024 ** 3, x: {} } } })).toEqual([
      '修改后 · 开启：是', '修改后 · 部门：信息技术部（编号 3）', '修改后 · 隐藏的人：（无）', '修改后 · 修改时间：2026-12-16 04:30:02', '修改后 · more：used_bytes：1 GB；x：（空）',
    ])
  })

  it('时间按本机的整天算，包括结束的那天', () => {
    const q = toQuery({ ...blank(), days: [new Date(2026, 11, 1), new Date(2026, 11, 31, 15, 30)] })
    expect([q.from, q.to]).toEqual([new Date(2026, 11, 1).toISOString(), new Date(2027, 0, 1).toISOString()])
  })
})
