import { describe, expect, it } from 'vitest'
import { isNoticeGone, nextRemindAt, noticeErrorText, noticeScopeLabel, noticeScopeText, readPercent, unreadNames } from './notices'
import { ApiError } from './rest'

const user = (id: number, display_name: string) => ({ id, display_name })

describe('公告显示规则', () => {
  it('发布范围', () => {
    expect(['all', 'depts', 'users'].map(noticeScopeLabel)).toEqual(['全员', '部门', '指定人员'])
    expect(noticeScopeText('all', 186)).toBe('全单位 186 人')
    expect(noticeScopeText('depts', 37)).toBe('部门 37 人')
  })

  it('百分比加起来是 100，有人没读时不写成 100%', () => {
    expect(readPercent({ read_count: 152, recipient_count: 186 })).toEqual({ read: 82, unread: 18 })
    expect(readPercent({ read_count: 1, recipient_count: 1000 })).toEqual({ read: 1, unread: 99 })
    expect(readPercent({ read_count: 999, recipient_count: 1000 })).toEqual({ read: 99, unread: 1 })
    expect(readPercent({ read_count: 5, recipient_count: 5 })).toEqual({ read: 100, unread: 0 })
    expect(readPercent({ read_count: 0, recipient_count: 0 })).toEqual({ read: 0, unread: 0 })
  })

  it('未读的人：列全或写总数', () => {
    expect(unreadNames({ count: 2, users: [user(1, '赵磊'), user(2, '刘洋')] })).toBe('赵磊、刘洋')
    expect(unreadNames({ count: 14, users: [user(1, '吴刚'), user(2, '郑凯')] })).toBe('吴刚、郑凯 等 14 人')
  })

  it('一小时内提醒过的，给出下次时间', () => {
    const now = Date.parse('2026-12-15T03:00:00Z')
    expect(nextRemindAt('2026-12-15T02:32:00Z', now)).toBe(Date.parse('2026-12-15T03:32:00Z'))
    expect(nextRemindAt('2026-12-15T02:00:00Z', now)).toBeUndefined()
    expect(nextRemindAt(null, now)).toBeUndefined()
  })

  it('失败原因', () => {
    expect(isNoticeGone(new ApiError(410, 'notice_recalled', ''))).toBe(true)
    expect(isNoticeGone(new TypeError('x'))).toBe(false)
    expect(noticeErrorText(new ApiError(410, 'notice_recalled', ''))).toBe('这条公告已撤回')
    expect(noticeErrorText(new TypeError('x'))).toContain('网络')
    expect(noticeErrorText(new ApiError(400, 'invalid_request', '标题太长'))).toBe('标题太长')
  })
})
