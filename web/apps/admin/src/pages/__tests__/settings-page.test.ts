import { ApiError } from '@im/core'
import type { AdminMessageSettings } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SettingsPage from '../org/SettingsPage.vue'
import { byText, click, fill, open, pageText, reset, settle, shows, typeConfirm } from './fake'
import { calls, on, sent } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

const GB = 1024 ** 3
const defaults: AdminMessageSettings = {
  recall_window: 120, group_max_members: 500, max_file_size: 4 * GB, type_rule: 'blacklist', extensions: [],
  dept_space_quota: 200 * GB, group_space_quota: 20 * GB, personal_space_quota: 5 * GB, trash_keep_days: 30,
  message_retention: { enabled: false, keep_years: 3 }, file_retention: { enabled: false, keep_years: 5 }, audit_log_keep_months: 0,
}
let stored = defaults
const PUT = 'PUT /admin/settings/messages'
const saveOff = (): boolean => (byText('button', '保存设置') as HTMLButtonElement).disabled
const keep = (what: string): Promise<void> => click(`[aria-label="${what}保留"] button`, '按期限清理')
const inBox = (text: string): Promise<void> => click('.el-message-box button', text)
const typeBox = (text: string): Promise<void> => typeConfirm(text, '保存设置')

describe('消息与文件设置', () => {
  beforeEach(() => {
    reset()
    stored = defaults
    on('GET /spaces/quotas', () => ({ items: [] }))
    on('GET /admin/depts', () => ({ items: [] }))
    on('GET /admin/settings/messages', () => ({ settings: stored, defaults }))
    on<AdminMessageSettings>(PUT, (s) => ({ settings: (stored = s), defaults }))
    on('GET /admin/retention/preview', () => ({
      run_at: new Date(2026, 11, 25, 1).toISOString(), messages_before: new Date(2023, 11, 25).toISOString(), message_count: 12345, file_count: 0, file_bytes: 0,
    }))
  })

  it('没取到时说清楚，可以重新加载', async () => {
    on('GET /admin/settings/messages', () => {
      throw new ApiError(429, 'rate_limited', '操作太频繁，请稍后再试')
    })
    await open(SettingsPage)
    expect(pageText()).toContain('消息与文件设置没有取到')
    on('GET /admin/settings/messages', () => ({ settings: stored, defaults }))
    await click('button', '重新加载')
    expect(pageText()).toContain('撤回时限')
    expect(saveOff()).toBe(true)
  })

  it('改普通设置直接保存；名单写错先指出来；改回原样不能保存', async () => {
    await open(SettingsPage)
    await fill('撤回时限（分钟）', '5')
    await fill('撤回时限（分钟）', '2')
    expect(saveOff()).toBe(true)
    await fill('撤回时限（分钟）', '5')
    await click('button', '按 MB 填')
    await fill('单文件上限（MB）', '500')
    await fill('文件扩展名', 'exe, tar.gz')
    await click('button', '保存设置')
    await shows('“tar.gz”不是扩展名')
    expect(sent(PUT)).toEqual([])
    await fill('文件扩展名', '.EXE bat')
    await click('button', '保存设置')
    await shows('消息与文件设置已保存')
    expect(sent(PUT)).toEqual([{ ...defaults, recall_window: 300, max_file_size: 500 * 1024 ** 2, extensions: ['exe', 'bat'] }])
    expect(saveOff()).toBe(true)
    expect((byText('input', '单文件上限（MB）') as HTMLInputElement).value).toBe('500')
  })

  it('开启清理：先显示会删多少，输入文字才能保存；取消什么都不改', async () => {
    await open(SettingsPage)
    await keep('聊天消息')
    await shows('到期消息和其中的图片、文件从服务器删除')
    await click('button', '保存设置')
    await shows('删除 2023-12-25 以前的消息，现在有 12,345 条')
    await shows('消息里的图片和文件一起删除')
    await shows('下一次清理是 2026-12-25 01:00')
    expect(sent('GET /admin/retention/preview')).toEqual([{ message_keep_years: 3 }])
    await inBox('取消')
    expect(sent(PUT)).toEqual([])
    expect(saveOff()).toBe(false)
    await click('button', '保存设置')
    await typeBox('清理')
    await shows('输入不一致')
    expect(sent(PUT)).toEqual([])
    await typeBox('按期限清理')
    await shows('消息与文件设置已保存')
    expect(sent(PUT)).toEqual([{ ...defaults, message_retention: { enabled: true, keep_years: 3 } }])
  })

  it('没有算出会删多少就不保存；缩短回收站、清理操作日志也要确认', async () => {
    on('GET /admin/retention/preview', () => {
      throw new ApiError(500, 'internal', '服务器出错了，请稍后再试')
    })
    await open(SettingsPage)
    await keep('聊天文件')
    await click('button', '保存设置')
    await shows('服务器出错了，请稍后再试')
    expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
    await click('[aria-label="聊天文件保留"] button', '不清理')
    await fill('回收站保留（天）', '7')
    await keep('操作日志')
    await click('button', '保存设置')
    await shows('回收站只保留 7 天（原来 30 天）')
    await shows('操作日志只保留 12 个月')
    await typeBox('按期限清理')
    expect(sent(PUT)).toEqual([{ ...defaults, trash_keep_days: 7, audit_log_keep_months: 12 }])
  })

  it('别人刚改过：不同的项合并保存；同一项、确认期间改的，都先换成最新的', async () => {
    await open(SettingsPage)
    stored = { ...defaults, group_max_members: 800 }
    await fill('撤回时限（分钟）', '5')
    await click('button', '保存设置')
    expect(sent(PUT)).toEqual([{ ...defaults, group_max_members: 800, recall_window: 300 }])
    // 别人把名单从禁止改成了只允许：名单的意思反过来了，不能合并
    stored = { ...stored, type_rule: 'whitelist', extensions: ['pdf'] }
    await fill('文件扩展名', 'exe')
    await click('button', '保存设置')
    await shows('消息与文件设置刚被别人改过：“')
    expect((byText('textarea', '文件扩展名') as HTMLTextAreaElement).value).toBe('pdf')
    await keep('聊天消息')
    await click('button', '保存设置')
    await shows('现在有 12,345 条')
    stored = { ...stored, trash_keep_days: 90 }
    await typeBox('按期限清理')
    await vi.waitFor(() => expect((byText('input', '回收站保留（天）') as HTMLInputElement).value).toBe('90'))
    expect(sent(PUT)).toHaveLength(1)
  })

  it('预估、核对途中改了表单：表单锁着，提交的只会是确认过的那一份', async () => {
    let answer!: () => void
    const preview = { run_at: new Date(2026, 11, 25, 1).toISOString(), messages_before: new Date(2016, 11, 25).toISOString(), message_count: 12, file_count: 0, file_bytes: 0 }
    on('GET /admin/retention/preview', () => new Promise((r) => (answer = () => r(preview))))
    await open(SettingsPage)
    await keep('聊天消息')
    await fill('聊天消息保留年数', '10')
    await click('button', '保存设置')
    expect(document.querySelector('.cols')!.hasAttribute('inert')).toBe(true)
    // jsdom 不拦 inert：假装还是改到了
    await fill('聊天消息保留年数', '1')
    await keep('聊天文件')
    answer()
    await shows('聊天消息只保留 10 年')
    await typeBox('按期限清理')
    await shows('消息与文件设置已保存')
    expect(sent(PUT)).toEqual([{ ...defaults, message_retention: { enabled: true, keep_years: 10 } }])
    await vi.waitFor(() => expect(document.querySelector('.cols')!.hasAttribute('inert')).toBe(false))
  })

  it('提交前最后一次取最新设置的时候打开清理：不会没有预估、没有确认就保存', async () => {
    await open(SettingsPage)
    await fill('撤回时限（分钟）', '5')
    let answer: (() => void) | undefined
    let times = 0
    on('GET /admin/settings/messages', () => (++times === 2 ? new Promise((r) => (answer = () => r({ settings: stored, defaults }))) : { settings: stored, defaults }))
    await click('button', '保存设置')
    await vi.waitFor(() => expect(answer).toBeTruthy())
    await keep('聊天消息')
    await fill('聊天消息保留年数', '1')
    answer!()
    await shows('消息与文件设置已保存')
    expect(sent(PUT)).toEqual([{ ...defaults, recall_window: 300 }])
    expect(pageText()).not.toContain('到期消息和其中的图片、文件从服务器删除')
  })

  it('操作日志月数：清空时输入框还在，关掉再打开还是原来的；只缩短它不用输入文字', async () => {
    stored = { ...defaults, audit_log_keep_months: 24 }
    await open(SettingsPage)
    const months = (): HTMLInputElement => byText('input', '操作日志保留月数') as HTMLInputElement
    months().value = ''
    months().dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    await fill('操作日志保留月数', '36')
    await click('[aria-label="操作日志保留"] button', '不清理')
    await keep('操作日志')
    expect(months().value).toBe('36')
    await fill('操作日志保留月数', '24')
    expect(saveOff()).toBe(true)
    await fill('操作日志保留月数', '12')
    await click('button', '保存设置')
    await inBox('保存设置')
    expect(sent(PUT)).toEqual([{ ...defaults, audit_log_keep_months: 12 }])
  })

  it('单文件上限：只换单位不填数，换回来还是原来的', async () => {
    stored = { ...defaults, max_file_size: 500 * 1024 ** 2 }
    await open(SettingsPage)
    await click('button', '按 GB 填')
    await click('button', '按 MB 填')
    expect((byText('input', '单文件上限（MB）') as HTMLInputElement).value).toBe('500')
    expect(saveOff()).toBe(true)
    await click('button', '按 GB 填')
    // 清空的时候先空着，不会马上变成最小值
    const gb = byText('input', '单文件上限（GB）') as HTMLInputElement
    gb.value = ''
    gb.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    expect(gb.value).toBe('')
    await fill('单文件上限（GB）', '2')
    await click('button', '按 MB 填')
    expect((byText('input', '单文件上限（MB）') as HTMLInputElement).value).toBe('2048')
  })

  it('文件类型：只允许、不允许各举各的例子；保留期写明哪几类会自动清理', async () => {
    await open(SettingsPage)
    const hint = () => byText('textarea', '文件扩展名').getAttribute('placeholder')
    expect(hint()).toBe('例如 exe, bat, msi')
    await click('.seg button', '只允许列出的')
    expect(hint()).toBe('例如 docx, xlsx, pdf')
    expect(pageText()).toContain('聊天消息和文件开启后每天 01:00 清理')
  })

  it('恢复默认：现在就是默认设置时照实说', async () => {
    await open(SettingsPage)
    await click('button', '恢复默认')
    await shows('现在就是默认设置')
    expect(saveOff()).toBe(true)
  })

  it('恢复默认：只填进表单，保存才生效', async () => {
    stored = { ...defaults, recall_window: 600, message_retention: { enabled: true, keep_years: 1 } }
    await open(SettingsPage)
    await click('button', '恢复默认')
    expect(sent(PUT)).toEqual([])
    await click('button', '保存设置')
    expect(sent(PUT)).toEqual([defaults])
  })
})
