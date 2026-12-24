/** 应用与机器人 · 群机器人：全局开关、限定部门、停用和启用。 */
import { ApiError } from '@im/core'
import type { RobotAdminItem, RobotSettings } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AppsPage from '../open/AppsPage.vue'
import { DEPTS, byText, click, open, pageText, reset, settle, shows, visible } from './fake'
import { on, sent } from './fake-client'
import { robot, robotSettings, robots } from './open-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const PUT = 'PUT /admin/robots/settings'
const squash = (s?: string | null): string => (s ?? '').replace(/\s+/g, ' ').trim()
const text = (sel: string): string => squash(document.querySelector(sel)?.textContent)
const cells = (): string[] => [...document.querySelectorAll('.robots tbody tr')].map((r) => [...r.querySelectorAll('td')].map((c) => squash(c.textContent)).join('|'))
const box = (): string => squash([...document.querySelectorAll('.el-message-box')].filter(visible).at(-1)?.textContent)
const tabNames = (): string[] => [...document.querySelectorAll('[role="tab"]')].map((t) => squash(t.textContent))
async function flip(): Promise<void> {
  document.querySelector<HTMLElement>('.stack .el-switch')!.click()
  await settle()
}

let items: RobotAdminItem[]
let now: RobotSettings
async function show(): Promise<void> {
  await open(AppsPage)
  await click('[role="tab"]', `群机器人${items.length || 0}`)
}

beforeEach(() => {
  reset()
  on('GET /admin/apps', () => ({ items: [] }))
  on('GET /admin/depts', () => ({ items: DEPTS }))
  items = [
    { robot: robot(), conv: { id: 40, name: '监控告警群' }, today_count: 23 },
    { robot: robot({ id: 22, name: '周报提醒', format: 'native', status: 'disabled' }), conv: { id: 41, name: '项目周会' }, today_count: 0 },
  ]
  robots(...items)
  now = robotSettings()
  on('GET /admin/robots/settings', () => now)
  on(PUT, (req: RobotSettings) => (now = { ...req, depts: req.dept_ids.map((id) => ({ id, name: DEPTS.find((d) => d.id === id)?.name ?? '' })) }))
})

describe('群机器人列表', () => {
  it('列出全部群的机器人；停用要先确认，启用不用', async () => {
    on('POST /admin/robots/21/disable', () => robot({ status: 'disabled', disabled_by_admin: true }))
    on('POST /admin/robots/22/enable', () => robot({ id: 22, name: '周报提醒', format: 'native' }))
    await show()
    expect(tabNames()).toEqual(['应用0', '群机器人2', '调用记录'])
    expect(squash(document.querySelector('.robots h2')!.textContent)).toBe('群机器人2 个，1 个启用')
    expect(cells()).toEqual(['告警机器人|监监控告警群|张张伟|企业微信格式|23|启用|停用', '周报提醒|项项目周会|张张伟|本系统格式|—|停用群里停用|禁止启用 启用'])
    await click('button', '停用 告警机器人')
    expect(box()).toContain('停用“监控告警群”里的“告警机器人”？')
    await click('.el-message-box button', '取消')
    expect(sent('POST /admin/robots/21/disable')).toHaveLength(0)
    await click('button', '停用 告警机器人')
    await click('.el-message-box button', '停用')
    expect(cells()[0]).toContain('停用管理员停用|启用')
    await click('button', '启用 周报提醒')
    expect(cells()[1]).toContain('|启用|停用')
    expect(sent('GET /admin/robots')).toHaveLength(1)
  })

  it('群里自己停用的，管理员可以直接禁止启用', async () => {
    on('POST /admin/robots/22/disable', () => robot({ id: 22, name: '周报提醒', status: 'disabled', disabled_by_admin: true }))
    await show()
    await click('button', '禁止启用 周报提醒')
    expect(box()).toContain('禁止启用“项目周会”里的“周报提醒”？')
    await click('.el-message-box button', '禁止启用')
    expect(sent('POST /admin/robots/22/disable')).toHaveLength(1)
    expect(cells()[1]).toMatch(/停用管理员停用\|启用$/)
  })

  it('一页列不完时不写总数，可以翻页；停用出错时重新取', async () => {
    on('GET /admin/robots', (q: { cursor?: string }) => (q.cursor ? { items: items.slice(1) } : { items: items.slice(0, 1), next_cursor: 'n2' }))
    on('POST /admin/robots/21/disable', () => {
      throw new ApiError(404, 'not_found', '机器人不存在')
    })
    await open(AppsPage)
    await click('[role="tab"]', '群机器人')
    expect(squash(document.querySelector('.robots h2')!.textContent)).toBe('群机器人')
    await click('button', '停用 告警机器人')
    await click('.el-message-box button', '停用')
    expect(sent('GET /admin/robots')).toHaveLength(2)
    await click('.robots button', '下一页')
    expect(cells()).toHaveLength(1)
    expect(cells()[0]).toContain('周报提醒')
    expect(tabNames()).toEqual(['应用0', '群机器人', '调用记录'])
  })
})

describe('全局设置', () => {
  it('关闭要先确认，没有确认的不变；关闭以后说明，再开启不用确认', async () => {
    await show()
    await flip()
    expect(box()).toContain('所有群机器人立即停止推送')
    await click('.el-message-box button', '取消')
    expect(sent(PUT)).toHaveLength(0)
    byText('.state', '已开启')
    await flip()
    await click('.el-message-box button', '全部停止')
    expect(sent(PUT)).toEqual([{ enabled: false, scope: 'all', dept_ids: [] }])
    await shows('配置都还在；重新开启后按各自的状态恢复')
    await flip()
    await shows('已开启')
    expect(sent(PUT)[1]).toEqual({ enabled: true, scope: 'all', dept_ids: [] })
  })

  it('只允许指定部门：至少选一个，缩小范围要确认；关闭时不带上还没保存的范围', async () => {
    await show()
    await click('.stack button', '指定部门的群')
    await click('.stack button', '保存范围')
    await shows('至少选一个部门')
    await click('input', '可以用群机器人的部门')
    await click('.el-tree-node__content', '信息技术部')
    await flip()
    await click('.el-message-box button', '全部停止')
    expect(sent(PUT)).toEqual([{ enabled: false, scope: 'all', dept_ids: [] }])
    await click('.stack button', '保存范围')
    expect(box()).toContain('其他群里的机器人立即停止推送')
    await click('.el-message-box button', '保存')
    expect(sent(PUT)[1]).toEqual({ enabled: false, scope: 'depts', dept_ids: [3] })
    expect(document.querySelectorAll('.stack .el-button--primary')).toHaveLength(0)
    await click('.stack button', '所有群')
    await click('.stack button', '保存范围')
    expect(sent(PUT)[2]).toEqual({ enabled: false, scope: 'all', dept_ids: [] })
  })

  it('别人也改了范围：不提交，换成最新的并说明', async () => {
    await show()
    await click('.stack button', '指定部门的群')
    await click('input', '可以用群机器人的部门')
    await click('.el-tree-node__content', '信息技术部')
    now = robotSettings({ scope: 'depts', dept_ids: [4], depts: [{ id: 4, name: '综合办公室' }] })
    await click('.stack button', '保存范围')
    await click('.el-message-box button', '保存')
    expect(sent(PUT)).toHaveLength(0)
    await shows('“哪些群可以用”已换成最新的')
    expect(pageText()).toContain('综合办公室')
  })

  it('选的部门刚被删了：重新取部门，写明是哪一个并去掉，原来就选着的留着', async () => {
    now = robotSettings({ scope: 'depts', dept_ids: [3], depts: [{ id: 3, name: '信息技术部' }] })
    await show()
    await click('input', '可以用群机器人的部门')
    await click('.el-tree-node__content', '综合办公室')
    on('GET /admin/depts', () => ({ items: DEPTS.filter((d) => ![3, 4].includes(d.id)) }))
    on(PUT, () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { dept_ids: 'not_found' } })
    })
    const before = sent('GET /admin/depts').length
    await click('.stack button', '保存范围')
    expect(sent(PUT)).toEqual([{ enabled: true, scope: 'depts', dept_ids: [3, 4] }])
    await shows('“综合办公室”已被删除，请重新选')
    expect(sent('GET /admin/depts')).toHaveLength(before + 1)
    expect(document.querySelectorAll('.stack .el-button--primary')).toHaveLength(0) // 只剩原来选着的，没有要保存的
    expect(text('.depts')).toContain('信息技术部')
  })

  it('没有取到时可以重新加载', async () => {
    on('GET /admin/robots/settings', () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await show()
    on('GET /admin/robots/settings', () => now)
    await click('.stack button', '重新加载')
    byText('.state', '已开启')
  })
})
