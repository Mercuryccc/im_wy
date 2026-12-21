import { describe, expect, it, vi } from 'vitest'

vi.mock('@im/ui', () => ({
  avatarColorVar: (name: string) => `var(--av-${name.length})`,
  avatarInitial: (name: string) => name.slice(0, 1),
}))
vi.mock('../../im/session', () => ({}))

const { badgeText, toCard } = await import('../notify')

describe('右下角提醒：卡片内容', () => {
  it('单聊：头像是发消息的人，能快速回复，带收到的时间', () => {
    const card = toCard(
      { key: 'm1', convId: 7, seq: 12, msgId: 'm1', title: '张伟', body: '现场照片我放到部门空间了', strong: false, avatarName: '张伟', group: false, reply: true },
      new Date(2026, 11, 22, 10, 42),
    )
    expect(card).toEqual({
      key: 'm1', convId: 7, seq: 12, msgId: 'm1', title: '张伟', body: '现场照片我放到部门空间了',
      initial: '张', color: 'var(--av-2)', group: false, time: '10:42', reply: true, strong: false,
    })
  })

  it('群聊：头像是群，不能快速回复', () => {
    const card = toCard(
      { key: 'm2', convId: 8, title: '信息技术部', body: '李娜：明天的会改到下午', strong: true, avatarName: '信息技术部', group: true, reply: false },
      new Date(2026, 11, 22, 9, 5),
    )
    expect(card).toMatchObject({ initial: '信', group: true, reply: false, strong: true, time: '09:05' })
  })

  it('任务栏未读角标：0 不显示，超过 99 写 99+', () => {
    expect(badgeText(0)).toBe('')
    expect(badgeText(7)).toBe('7')
    expect(badgeText(99)).toBe('99')
    expect(badgeText(100)).toBe('99+')
  })
})
