/** 应用与机器人 · 应用列表和详情：能力标签、选中、停用要确认、启用。 */
import { ApiError } from '@im/core'
import type { OpenApp } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AppsPage from '../open/AppsPage.vue'
import { DEPTS, byText, choose, click, fill, open, pageText, reset, settle, shows } from './fake'
import { on, sent } from './fake-client'
import { app, robots } from './open-data'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const text = (sel: string): string => document.querySelector(sel)?.textContent?.replace(/\s+/g, ' ').trim() ?? ''
const cells = (): string[] => [...document.querySelectorAll('.list tbody tr')].map((r) => [...r.querySelectorAll('td')].map((c) => c.textContent?.trim()).join('|'))
let apps: OpenApp[]

beforeEach(() => {
  reset()
  apps = [
    app({ id: 5, name: '单点登录测试系统', app_id: 'sso-test', scopes: ['sso:login'], secret_last4: '3e9a', contact: '信息技术部' }),
    app({ id: 7, name: '备份脚本', scopes: ['msg:send', 'file:upload'] }),
    app({ id: 8, name: '通讯录导出', scopes: ['contact:read'], status: 'disabled', icon_url: '/api/v1/apps/8/icon?v=2' }),
  ]
  on('GET /admin/apps', () => ({ items: apps }))
  on('GET /admin/depts', () => ({ items: DEPTS }))
  robots()
  for (const a of apps) on(`GET /admin/apps/${a.id}`, () => apps.find((x) => x.id === a.id))
})

describe('应用列表和详情', () => {
  it('列出能力和状态，默认打开第一个，点一行换成它', async () => {
    await open(AppsPage)
    expect(text('.list h2')).toBe('已登记应用3 个，2 个启用')
    expect(cells()).toEqual(['单单点登录测试系统|单点登录|启用|—', '备备份脚本|发消息传文件|启用|—', '通讯录导出|读通讯录|停用|—'])
    expect(document.querySelector('.list img')?.getAttribute('src')).toBe('/api/v1/apps/8/icon?v=2')
    expect(text('.panel .name')).toBe('单点登录测试系统登记人 王强 · 对接方 信息技术部')
    expect(text('.panel dl')).toContain('sso-test')
    expect(text('.panel dl')).toContain('••••••••••••3e9a')
    await click('.list button', '备备份脚本')
    expect(text('.panel .name h2')).toBe('备份脚本')
    expect(document.querySelectorAll('tr.is-current')).toHaveLength(1)
    expect(text('tr.is-current')).toContain('备份脚本')
  })

  it('停用要先确认，启用不用', async () => {
    on('POST /admin/apps/5/disable', () => ({ ...apps[0], status: 'disabled' }))
    on('POST /admin/apps/5/enable', () => apps[0])
    await open(AppsPage)
    await click('.panel button', '停用应用')
    expect(document.querySelector('.el-message-box')?.textContent).toContain('“单点登录测试系统”不能再调用开放接口和单点登录')
    await click('.el-message-box button', '取消')
    expect(sent('POST /admin/apps/5/disable')).toHaveLength(0)
    await click('.panel button', '停用应用')
    await click('.el-message-box button', '停用应用')
    expect(sent('POST /admin/apps/5/disable')).toHaveLength(1)
    expect(text('.list h2')).toBe('已登记应用3 个，1 个启用')
    await click('.panel button', '启用应用')
    expect(sent('POST /admin/apps/5/enable')).toHaveLength(1)
    byText('.panel button', '停用应用')
  })

  it('停用、换图标途中点了别的应用：返回后照样改列表，出错时重新取', async () => {
    let finish = (_: unknown): void => undefined
    const wait = (): Promise<unknown> => new Promise((resolve) => (finish = resolve))
    on('POST /admin/apps/5/disable', wait)
    on('DELETE /admin/apps/8/icon', wait)
    await open(AppsPage)
    const disable = async (): Promise<void> => {
      await click('.panel button', '停用应用')
      await click('.el-message-box button', '停用应用')
      await click('.list button', '备备份脚本')
      expect(text('.panel .name h2')).toBe('备份脚本')
    }
    await disable()
    finish({ ...apps[0], status: 'disabled' })
    await settle()
    expect(text('.list h2')).toBe('已登记应用3 个，1 个启用')
    expect(cells()[0]).toBe('单单点登录测试系统|单点登录|停用|—')

    await click('.list button', '通讯录导出')
    await click('.panel button', '去掉图标')
    await click('.list button', '备备份脚本')
    finish(undefined)
    await settle()
    expect(document.querySelector('.list img')).toBeNull()

    on('POST /admin/apps/5/disable', () => wait().then(() => Promise.reject(new ApiError(404, 'not_found', '应用不存在'))))
    await open(AppsPage)
    const before = sent('GET /admin/apps').length
    await disable()
    apps = apps.slice(1)
    finish(undefined)
    await settle()
    expect(sent('GET /admin/apps')).toHaveLength(before + 1)
    expect(cells()).toHaveLength(2)
    expect(text('.panel .name h2')).toBe('备份脚本')
  })

  it('没有取到时说明，停用出错时重新取', async () => {
    on('GET /admin/apps', () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await open(AppsPage)
    expect(text('.list')).toContain('没有取到应用')
    expect(document.querySelector('.panel')).toBeNull()

    on('GET /admin/apps', () => ({ items: apps }))
    on('POST /admin/apps/5/disable', () => {
      throw new ApiError(404, 'not_found', '应用不存在')
    })
    await open(AppsPage)
    const before = sent('GET /admin/apps').length
    await click('.panel button', '停用应用')
    await click('.el-message-box button', '停用应用')
    await settle()
    expect(sent('GET /admin/apps')).toHaveLength(before + 1)
  })
})

describe('修改应用', () => {
  const patched = (id = 7): unknown[] => sent(`PATCH /admin/apps/${id}`)
  const box = (label: string): HTMLInputElement => document.querySelector<HTMLInputElement>(`[aria-label="${label}"]`)!
  const saving = (): HTMLButtonElement => byText('.panel button', '保存') as HTMLButtonElement
  /** 打开“备份脚本”；保存时把改的项合进去再返回，和服务端一样。 */
  async function backup(): Promise<void> {
    on('PATCH /admin/apps/7', ({ visible_scope, group_ids, ...rest }: Partial<OpenApp>) => {
      apps = apps.map((a) => (a.id === 7 ? { ...a, ...rest, updated_at: '2026-12-20T01:00:00Z', ...(visible_scope && { visible_scope: { ...visible_scope, depts: [], users: [] } }), ...(group_ids && { group_ids, groups: group_ids.map((id) => ({ id, name: '监控告警群' })) }) } : a))
      return apps[1]
    })
    await open(AppsPage)
    await click('.list button', '备备份脚本')
  }

  it('只提交改过的项，保存后不能再点', async () => {
    on('GET /admin/apps/group-options', () => ({ items: [{ id: 1031, name: '监控告警群', member_count: 9 }] }))
    await backup()
    expect(saving().disabled).toBe(true)
    await fill('部门和联系人', ' 信息技术部 张伟 ')
    await choose('可发消息的群', '监控', '监控告警群')
    expect(sent('GET /admin/apps/group-options').at(-1)).toEqual({ q: '监控' })
    await fill('IP 白名单', '10.10.2.0/24，10.10.2.0/24\n10.10.3.7\n')
    await click('.panel button', '全部人员')
    await click('.panel button', '保存')
    expect(patched()).toEqual([{ contact: '信息技术部 张伟', group_ids: [1031], ip_allowlist: ['10.10.2.0/24', '10.10.3.7'], visible_scope: { all: true, dept_ids: [], user_ids: [] } }])
    expect(text('.panel .name')).toContain('对接方 信息技术部 张伟')
    expect(box('IP 白名单').value).toBe('10.10.2.0/24\n10.10.3.7')
    expect(saving().disabled).toBe(true)
  })

  it('打开已有群的应用：标签上是群名，取不到名称的写编号', async () => {
    apps[1] = { ...apps[1]!, group_ids: [1031, 1032], groups: [{ id: 1031, name: '监控告警群' }, { id: 1032, name: '' }] }
    await backup()
    expect([...box('可发消息的群').closest('.el-select')!.querySelectorAll('.el-select__tags-text')].map((e) => e.textContent!.trim())).toEqual(['监控告警群', '群 #1032'])
    expect(saving().disabled).toBe(true)
  })

  it('开单点登录：默认 OIDC，要填回跳地址；去掉发消息时不带群', async () => {
    apps[1] = { ...apps[1]!, group_ids: [1031], groups: [{ id: 1031, name: '监控告警群' }] }
    await backup()
    for (const label of ['单点登录（OIDC / CAS）', '发消息（通知和卡片消息）', '上传文件']) await click('.panel .el-checkbox', label)
    await click('.panel button', '保存')
    await shows('单点登录的应用必须填')
    await fill('登录回跳地址', 'http://a.unit.local/cb')
    await click('.panel button', '保存')
    await shows('每行一个以 https:// 开头的地址')
    expect(patched()).toEqual([])
    await fill('登录回跳地址', 'https://a.unit.local/cb?x=1,2\nhttps://b.unit.local/cb')
    await click('.panel button', '保存')
    expect(patched()).toEqual([{ scopes: ['sso:login'], group_ids: [], sso_protocol: 'oidc', redirect_uris: ['https://a.unit.local/cb?x=1,2', 'https://b.unit.local/cb'] }])
  })

  it('没有填的、写错的不提交；接口说不对的写在那一项下面', async () => {
    await backup()
    await fill('例如 巡检脚本', ' ')
    await fill('IP 白名单', '10.10.2.0/24 abc')
    await click('.panel button', '保存')
    for (const part of ['请填写名称', '“abc”不是 IP 地址或 IP 段']) await shows(part)
    await fill('IP 白名单', '')
    await click('.panel button', '保存')
    await shows('调用开放接口的应用必须限定来源 IP')
    expect(patched()).toEqual([])
    on('PATCH /admin/apps/7', () => {
      throw new ApiError(409, 'conflict', '已经有叫“巡检”的应用')
    })
    await fill('例如 巡检脚本', '巡检')
    await fill('IP 白名单', '10.10.3.7')
    await click('.panel button', '保存')
    await shows('已经有叫“巡检”的应用')
    expect(saving().disabled).toBe(false)
  })

  it('别人刚改过：不同的项一起保留，同一项不提交并说明', async () => {
    await backup()
    await fill('部门和联系人', '运维组')
    apps[1] = { ...apps[1]!, desc: '别人写的说明' }
    await click('.panel button', '保存')
    expect(patched()).toEqual([{ contact: '运维组' }])
    expect(document.querySelector<HTMLInputElement>('[placeholder^="员工在应用信息"]')!.value).toBe('别人写的说明')
    await fill('部门和联系人', '甲')
    apps[1] = { ...apps[1]!, contact: '乙' }
    await click('.panel button', '保存')
    expect(patched()).toHaveLength(1)
    expect(pageText()).toContain('这个应用刚被别人改过：“对接方”已换成最新的')
    expect(text('.panel .name')).toContain('对接方 乙')
  })

  it('去掉的能力又勾回来：中间停用过，协议、没有后端和群都照原来的', async () => {
    on('POST /admin/apps/7/disable', () => (apps[1] = { ...apps[1]!, status: 'disabled' }))
    const cas = { scopes: ['sso:login'], ip_allowlist: [], redirect_uris: ['https://a.unit.local/cb'] }
    const cases: Array<[Partial<OpenApp>, string]> = [
      [{ ...cas, sso_protocol: 'cas' }, '单点登录（OIDC / CAS）'],
      [{ ...cas, sso_protocol: 'oidc', oidc_public_client: true }, '单点登录（OIDC / CAS）'],
      [{ scopes: ['msg:send', 'file:upload'], group_ids: [1031], groups: [{ id: 1031, name: '监控告警群' }] }, '发消息（通知和卡片消息）'],
    ]
    for (const [over, label] of cases) {
      const before = patched().length
      apps[1] = app({ id: 7, name: '备份脚本', ...over })
      await backup()
      await click('.panel .el-checkbox', label)
      await click('.panel button', '停用应用')
      await click('.el-message-box button', '停用应用')
      await click('.panel .el-checkbox', label)
      expect(saving().disabled).toBe(true)
      await fill('部门和联系人', '运维组')
      await click('.panel button', '保存')
      expect(patched().slice(before)).toEqual([{ contact: '运维组' }])
    }
  })

  it('去掉单点登录时别人也改了能力：协议照原来的，再保存不会变成 OIDC', async () => {
    apps[1] = app({ id: 7, name: '备份脚本', scopes: ['sso:login', 'file:upload'], sso_protocol: 'cas', redirect_uris: ['https://a.unit.local/cb'] })
    await backup()
    await click('.panel .el-checkbox', '单点登录（OIDC / CAS）')
    apps[1] = { ...apps[1]!, scopes: ['sso:login', 'contact:read'] }
    await click('.panel button', '保存')
    expect(patched()).toEqual([])
    await shows('“允许它做什么”已换成最新的')
    await fill('部门和联系人', '运维组')
    await click('.panel button', '保存')
    expect(patched()).toEqual([{ contact: '运维组' }])
  })

  it('去掉能力时别人也改了能力，还清空了它的设置：不把旧的群、“没有后端”改回去', async () => {
    const groups = { group_ids: [1031], groups: [{ id: 1031, name: '监控告警群' }] }
    const cases: Array<[Partial<OpenApp>, string, Partial<OpenApp>]> = [
      [{ scopes: ['msg:send', 'file:upload'], ...groups }, '发消息（通知和卡片消息）', { scopes: ['msg:send', 'file:upload', 'contact:read'], group_ids: [], groups: [] }],
      [{ scopes: ['sso:login', 'file:upload'], sso_protocol: 'oidc', oidc_public_client: true, redirect_uris: ['https://a.unit.local/cb'] }, '单点登录（OIDC / CAS）', { scopes: ['sso:login', 'contact:read'], oidc_public_client: false }],
    ]
    for (const [over, label, theirs] of cases) {
      apps[1] = app({ id: 7, name: '备份脚本', ...over })
      await backup()
      await click('.panel .el-checkbox', label)
      apps[1] = { ...apps[1]!, ...theirs }
      await click('.panel button', '保存')
      await shows('请核对后重新修改')
      expect(saving().disabled).toBe(true)
      expect(patched()).toEqual([])
    }
  })

  it('去掉“发消息”以后别人清空了群，换凭证时取到最新的：再勾回来不带出旧的群', async () => {
    apps[1] = { ...apps[1]!, group_ids: [1031], groups: [{ id: 1031, name: '监控告警群' }] }
    await backup()
    await click('.panel .el-checkbox', '发消息（通知和卡片消息）')
    apps[1] = { ...apps[1]!, group_ids: [], groups: [] }
    await click('.panel button', '轮换凭证')
    await click('.el-message-box button', '取消')
    await click('.panel .el-checkbox', '发消息（通知和卡片消息）')
    await fill('部门和联系人', '运维组')
    await click('.panel button', '保存')
    expect(patched()).toEqual([{ contact: '运维组' }])
  })

  it('别人刚加的群跟着“发消息”一起去掉', async () => {
    await backup()
    await click('.panel .el-checkbox', '发消息（通知和卡片消息）')
    apps[1] = { ...apps[1]!, group_ids: [1031], groups: [{ id: 1031, name: '监控告警群' }] }
    await click('.panel button', '保存')
    expect(patched()).toEqual([{ scopes: ['file:upload'], group_ids: [] }])
  })

  it('别人刚去掉单点登录：说明“没有后端”没有保存，不说已保存', async () => {
    apps[1] = app({ id: 7, name: '备份脚本', scopes: ['sso:login', 'file:upload'], sso_protocol: 'oidc', redirect_uris: ['https://a.unit.local/cb'] })
    await backup()
    await click('.panel .el-checkbox', '对方没有后端（不用 Secret，必须用 PKCE）')
    apps[1] = { ...apps[1]!, scopes: ['file:upload'], sso_protocol: '' }
    await click('.panel button', '保存')
    await shows('“没有后端”用不上了，没有保存')
    expect(patched()).toEqual([])
    expect(pageText()).not.toContain('已保存')
  })

  it('接口说不对的那一项没有显示时，用提示条说没有保存', async () => {
    await backup()
    on('PATCH /admin/apps/7', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { sso_protocol: 'required' } })
    })
    await fill('部门和联系人', '运维组')
    await click('.panel button', '保存')
    await shows('没有保存：登录协议必填')
  })

  it('部门没有取到时说明；选的部门刚被删了，写明是哪一个并去掉，原来就选着的留着', async () => {
    let gone = false
    on('GET /admin/depts', () => ({ items: DEPTS.filter((d) => !gone || ![3, 4].includes(d.id)) }))
    await backup()
    await click('input', '可见的部门')
    await click('.el-tree-node__content', '综合办公室')
    gone = true
    on('PATCH /admin/apps/7', () => {
      throw new ApiError(400, 'invalid_request', '请求参数不对', { fields: { 'visible_scope.dept_ids': 'not_found' } })
    })
    await click('.panel button', '保存')
    expect(patched()).toEqual([{ visible_scope: { all: false, dept_ids: [3, 4], user_ids: [] } }])
    await shows('“综合办公室”已被删除，请重新选')
    expect(saving().disabled).toBe(true)

    on('GET /admin/depts', () => {
      throw new ApiError(500, 'internal', '服务器出错了')
    })
    await open(AppsPage)
    await shows('服务器出错了')
  })

  it('没有保存就换应用要先问；停用不影响正在改的内容', async () => {
    on('POST /admin/apps/7/disable', () => ({ ...apps[1], status: 'disabled' }))
    await backup()
    await fill('部门和联系人', '运维组')
    await click('.list button', '单单点登录测试系统')
    expect(document.querySelector('.el-message-box')?.textContent).toContain('“备份脚本”的修改还没有保存，换到“单点登录测试系统”？')
    await click('.el-message-box button', '取消')
    expect(text('.panel .name h2')).toBe('备份脚本')
    await click('.panel button', '停用应用')
    await click('.el-message-box button', '停用应用')
    byText('.panel button', '启用应用')
    expect(document.querySelector<HTMLInputElement>('[placeholder="部门和联系人"]')!.value).toBe('运维组')
    await click('.list button', '单单点登录测试系统')
    await click('.el-message-box button', '不保存')
    expect(text('.panel .name h2')).toBe('单点登录测试系统')
  })
})
