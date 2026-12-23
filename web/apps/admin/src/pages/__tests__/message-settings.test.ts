import type { AdminMessageSettings, AdminRetentionPreview } from '@im/protocol'
import { describe, expect, it } from 'vitest'
import { applyPatch, losses, shortened, splitTypes, toForm, typesProblem } from '../org/messageSettings'

const GB = 1024 ** 3
const settings = (over: Partial<AdminMessageSettings> = {}): AdminMessageSettings => ({
  recall_window: 120, group_max_members: 500, max_file_size: 4 * GB, type_rule: 'blacklist', extensions: ['exe'],
  dept_space_quota: 200 * GB, group_space_quota: 20 * GB, personal_space_quota: 5 * GB, trash_keep_days: 30,
  message_retention: { enabled: false, keep_years: 3 }, file_retention: { enabled: false, keep_years: 5 }, audit_log_keep_months: 0, ...over,
})
const on = (keep_years: number): { enabled: boolean; keep_years: number } => ({ enabled: true, keep_years })

describe('消息与文件设置的转换', () => {
  it('换算成分钟、MB、GB；全部写回去和原来一样', () => {
    const s = settings({ extensions: ['exe', 'bat'], message_retention: on(2), audit_log_keep_months: 12 })
    expect(toForm(s)).toMatchObject({ recall: 2, fileMB: 4096, dept: 200, types: { rule: 'blacklist', text: 'exe, bat' }, logs: { enabled: true, months: 12 } })
    expect(applyPatch(settings(), toForm(s))).toEqual(s)
  })

  it('只写改过的项：接口里存的不是整 GB、整 MB 时，没改就原样交回', () => {
    const odd = settings({ max_file_size: 1_500_000, dept_space_quota: GB + 1, personal_space_quota: 1 })
    expect(toForm(odd)).toMatchObject({ fileMB: 1, dept: 1, personal: 1 })
    expect(applyPatch(odd, { recall: 5 })).toEqual({ ...odd, recall_window: 300 })
    expect(applyPatch(odd, { dept: 2 }).dept_space_quota).toBe(2 * GB)
  })

  it('扩展名：分隔、大小写、开头的点都整理好；写错的指出来', () => {
    expect(splitTypes(' .EXE，*.bat、msi;\n exe  gz ')).toEqual(['exe', 'bat', 'msi', 'gz'])
    const p = (text: string, rule = 'blacklist'): string => typesProblem({ rule, text })
    expect([p(''), p('exe, 7z')]).toEqual(['', ''])
    expect(p('tar.gz')).toContain('“tar.gz”不是扩展名')
    expect(p('exe *')).toContain('“*”不是扩展名')
    expect(p(' ', 'whitelist')).toBe('只允许列出的类型时，至少写一个')
    expect(p(Array.from({ length: 201 }, (_, i) => `e${i}`).join(' '))).toBe('最多 200 个，现在有 201 个')
  })
})

describe('保存后会删掉什么', () => {
  it('开启、缩短要预估；延长、关闭、只改年数不用', () => {
    expect(shortened(settings(), settings({ message_retention: on(3) }))).toEqual({ message_keep_years: 3 })
    expect(shortened(settings({ file_retention: on(5) }), settings({ file_retention: on(4) }))).toEqual({ file_keep_years: 4 })
    for (const [a, b] of [[on(3), on(4)], [on(3), on(3)], [on(3), { enabled: false, keep_years: 1 }], [{ enabled: false, keep_years: 3 }, { enabled: false, keep_years: 1 }]] as const) {
      expect(shortened(settings({ message_retention: a }), settings({ message_retention: b }))).toBeUndefined()
    }
  })

  it('每一项说清楚删什么、删多少', () => {
    const preview: AdminRetentionPreview = {
      run_at: new Date(2026, 11, 25, 1).toISOString(), messages_before: new Date(2023, 11, 25).toISOString(), message_count: 12345,
      files_before: new Date(2021, 11, 25).toISOString(), file_count: 0, file_bytes: 0,
    }
    const next = settings({ message_retention: on(3), file_retention: on(5), trash_keep_days: 7, audit_log_keep_months: 6 })
    expect(losses(settings(), next, preview)).toEqual([
      '聊天消息只保留 3 年：删除 2023-12-25 以前的消息，现在有 12,345 条。消息里的图片和文件一起删除，聊天文件设为不清理或期限更长也一样；公网 AI 的留存记录和调用记录也按这个期限删除。下一次清理是 2026-12-25 01:00，之后每天 01:00。',
      '聊天文件只保留 5 年：删除 2021-12-25 以前上传的，现在还没有这么早的。文件库和公告附件不清理。下一次清理是 2026-12-25 01:00，之后每天 01:00。',
      '回收站只保留 7 天（原来 30 天）：文件库里超过天数的文件，在下一次清理（每天 03:00）时彻底删除。',
      '操作日志只保留 6 个月：运维在服务器上执行清理命令时，更早的会被删除。',
    ])
    expect(losses(settings({ audit_log_keep_months: 6 }), settings({ trash_keep_days: 60, audit_log_keep_months: 12 }))).toEqual([])
    expect(losses(settings({ audit_log_keep_months: 6 }), settings())).toEqual([])
  })
})
