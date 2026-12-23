import { ApiError } from '@im/core'
import type { AdminMessageSettings } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SettingsPage from '../org/SettingsPage.vue'
import { byText, click, fill, open, pageText, reset, shows } from './fake'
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
async function typeBox(text: string): Promise<void> {
  const input = document.querySelector<HTMLInputElement>('.el-message-box input')!
  input.value = text
  input.dispatchEvent(new Event('input', { bubbles: true }))
  await inBox('保存设置')
}

describe('消息与文件设置', () => {
  beforeEach(() => {
    reset()
    stored = defaults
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
    await shows('到期消息从服务器删除')
    await click('button', '保存设置')
    await shows('删除 2023-12-25 以前的消息，现在有 12,345 条')
    await shows('2026-12-25 01:00 第一次清理')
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
    await inBox('保存设置')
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
    await shows('消息与文件设置刚被别人改过')
    expect((byText('textarea', '文件扩展名') as HTMLTextAreaElement).value).toBe('pdf')
    await keep('聊天消息')
    await click('button', '保存设置')
    await shows('现在有 12,345 条')
    stored = { ...stored, trash_keep_days: 90 }
    await typeBox('按期限清理')
    await vi.waitFor(() => expect((byText('input', '回收站保留（天）') as HTMLInputElement).value).toBe('90'))
    expect(sent(PUT)).toHaveLength(1)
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
