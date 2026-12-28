import { describe, expect, it } from 'vitest'
import {
  appNames,
  conversationTitle,
  messageSummary,
  conversationPreview,
  messageTime,
  formatListTime,
  formatMessageTime,
  dayLabel,
  systemMessageText,
  recallText,
  conversationCaps,
  readonlyText,
  splitText,
  readStats,
  buildMessageRows,
  mentionNames,
  answersMe,
  senderLabel,
  formatFileSize,
  fileBadge,
} from './present'
import { trimUrl } from './markdown'
import type { StoredConversation, StoredMessage } from './store-adapter'

const names: Record<number, string> = { 9: '王强', 21: '李娜', 12: '赵磊', 17: '张伟', 31: '刘洋' }
const ctx = { meId: 9, nameOf: (id: number) => names[id] }
const T0 = new Date(2027, 0, 11, 10, 45).getTime() // 2027-01-11 10:45 本地时间，周一

function text(content: Record<string, unknown>, extra: Partial<StoredMessage> = {}): StoredMessage {
  return {
    conv_id: 1024,
    seq: 1,
    id: '0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60',
    sender_kind: 'user',
    sender_id: 21,
    kind: 'text',
    content,
    hlc: String(1799430000000 * 65536 + 1),
    created_at: '2027-01-11T02:42:12.345Z',
    origin: 'online',
    ...extra,
  }
}

describe('会话标题与摘要', () => {
  it('群用群名，单聊用对方姓名，文件传输助手固定文字，应用会话用标题', () => {
    expect(conversationTitle({ type: 'group', name: '信息技术部' })).toBe('信息技术部')
    expect(conversationTitle({ type: 'direct', peer_user: { id: 17, display_name: '张伟' } })).toBe('张伟')
    expect(conversationTitle({ type: 'self' })).toBe('文件传输助手')
    expect(conversationTitle({ type: 'app', title: '差旅费标准' })).toBe('差旅费标准')
  })

  it('摘要：文字取前 50 字，各类消息按 messages.md 的摘要列', () => {
    expect(messageSummary(text({ text: 'a'.repeat(60) }))).toBe(`${'a'.repeat(50)}…`)
    expect(messageSummary(text({ text: '收到' }))).toBe('收到')
    expect(messageSummary(text({ file: { name: 'V1 技术设计.docx' } }, { kind: 'file' }))).toBe('[文件] V1 技术设计.docx')
    expect(messageSummary(text({}, { kind: 'image' }))).toBe('[图片]')
    expect(messageSummary(text({}, { kind: 'sticker' }))).toBe('[表情]')
    expect(messageSummary(text({ title: '数据库告警' }, { kind: 'card' }))).toBe('[卡片] 数据库告警')
    expect(messageSummary(text({}, { kind: 'future_kind' }))).toBe('[暂不支持的消息，请升级客户端]')
    expect(messageSummary(text({ text: 'x' }, { recalled: { by: 21, at: '' } }))).toBe('撤回了一条消息')
  })

  it('群会话的预览带发送者姓名，本人显示“我：”，单聊不带', () => {
    const last = text({ text: '明天上午十点评审' }, { sender_id: 21 })
    expect(conversationPreview({ type: 'group', max_seq: 1, last_msg: last } as StoredConversation, ctx)).toBe('李娜：明天上午十点评审')
    expect(conversationPreview({ type: 'group', max_seq: 1, last_msg: { ...last, sender_id: 9 } } as StoredConversation, ctx)).toBe('我：明天上午十点评审')
    expect(conversationPreview({ type: 'direct', max_seq: 1, last_msg: last } as StoredConversation, ctx)).toBe('明天上午十点评审')
    // AI 对话里知识库的回答：写第一个出处；没有页码的只写文件名
    const kb = (sources: unknown[]) => ({ type: 'app', max_seq: 1, last_msg: { ...last, sender_kind: 'app', kind: 'markdown', content: { text: '根据文件库' }, ai: { sources } } }) as unknown as StoredConversation
    expect(conversationPreview(kb([{ file_name: '差旅费管理办法.pdf', page: 3 }, { file_name: '另一个.docx' }]), ctx)).toBe('出处：差旅费管理办法.pdf 第 3 页')
    expect(conversationPreview(kb([{ file_name: '个人备忘.txt' }]), ctx)).toBe('出处：个人备忘.txt')
    expect(conversationPreview(kb([]), ctx)).toBe('根据文件库')
    // 群里的应用、机器人：名称接口接入前显示类别
    expect(senderLabel({ sender_kind: 'robot', sender_id: 3 }, ctx.nameOf)).toBe('机器人')
    expect(senderLabel({ sender_kind: 'app', sender_id: 3 }, ctx.nameOf)).toBe('应用')
    expect(senderLabel({ sender_kind: 'user', sender_id: 404 }, ctx.nameOf)).toBe('某同事')
  })

  it('最后一件事是撤回：写明是谁撤回的，和消息流里的提示一样', () => {
    const event = (c: object, type = 'group') => conversationPreview({ type, max_seq: 2, last_msg: { ...text({ event: 'recall', msg_id: 'm1', ...c }), kind: 'system', sender_kind: 'system', sender_id: 0 } } as StoredConversation, ctx)
    const by = (actor_id: number, msg_sender_id: number, more = {}) => ({ actor_kind: 'user', actor_id, msg_sender_id, ...more })
    expect([event(by(21, 21)), event(by(9, 9)), event(by(12, 21)), event(by(12, 9)), event(by(17, 17), 'direct')]).toEqual(
      ['李娜撤回了一条消息', '你撤回了一条消息', '赵磊（群管理员）撤回了李娜的一条消息', '赵磊（群管理员）撤回了你的一条消息', '张伟撤回了一条消息'])
    expect([event(by(12, 21, { msg_sender_kind: 'robot' })), event(by(3, 3, { actor_kind: 'app', msg_sender_kind: 'app' }))]).toEqual(['赵磊（群管理员）撤回了机器人的一条消息', '应用撤回了一条消息'])
    // 最后一条就是被撤回的那条：也一样，不带“某某：”
    const last = (recalled: object, type = 'group') => conversationPreview({ type, max_seq: 1, last_msg: text({}, { content: undefined, recalled: recalled as never }) } as StoredConversation, ctx)
    expect([last({ by: 21, at: '' }), last({ by: 12, at: '' }), last({ by: 21, at: '' }, 'direct')]).toEqual(['李娜撤回了一条消息', '赵磊（群管理员）撤回了李娜的一条消息', '李娜撤回了一条消息'])
  })

  it('消息时间优先取写库时间，没有时取 HLC 的高 48 位', () => {
    expect(messageTime(text({ text: 'a' }))).toBe(Date.parse('2027-01-11T02:42:12.345Z'))
    expect(messageTime({ hlc: String(1799430000000 * 65536 + 7) })).toBe(1799430000000)
  })
})

describe('时间格式', () => {
  it('会话列表：今天显示时刻，昨天、本周显示星期，更早显示日期', () => {
    const clock = (h: number, m: number) => new Date(2027, 0, 11, h, m).getTime()
    expect(formatListTime(0)).toBe('')
    expect(formatListTime(clock(10, 42), T0)).toBe('10:42')
    expect(formatListTime(clock(23, 59), T0)).toBe('23:59')
    expect(formatListTime(new Date(2027, 0, 10, 22, 3).getTime(), T0)).toBe('昨天')
    expect(formatListTime(new Date(2027, 0, 8, 9, 0).getTime(), T0)).toBe('周五')
    expect(formatListTime(new Date(2027, 0, 5, 9, 0).getTime(), T0)).toBe('周二')
    expect(formatListTime(new Date(2027, 0, 4, 9, 0).getTime(), T0)).toBe('1 月 4 日') // 整一周之前显示日期，“周一”会让人以为是今天
    expect(formatListTime(new Date(2026, 11, 11, 9, 0).getTime(), T0)).toBe('2026 年 12 月 11 日') // 往年带年份
    expect(formatListTime(new Date(2025, 11, 11, 9, 0).getTime(), T0)).toBe('2025 年 12 月 11 日')
    // 同年更早的日期不带年份
    expect(formatListTime(new Date(2027, 0, 2, 9, 0).getTime(), T0)).toBe('1 月 2 日')
  })

  it('消息流：分隔线与气泡旁的时间', () => {
    expect(dayLabel(T0, T0)).toBe('今天')
    expect(dayLabel(new Date(2027, 0, 10, 17, 48).getTime(), T0)).toBe('昨天')
    expect(dayLabel(new Date(2027, 0, 8, 9, 12).getTime(), T0)).toBe('1 月 8 日')
    expect(formatMessageTime(T0, T0)).toBe('10:45')
    expect(formatMessageTime(new Date(2027, 0, 10, 17, 48).getTime(), T0)).toBe('昨天 17:48')
    expect(formatMessageTime(new Date(2026, 11, 10, 9, 12).getTime(), T0)).toBe('2026 年 12 月 10 日 09:12')
    expect(formatMessageTime(new Date(2027, 0, 6, 9, 12).getTime(), T0)).toBe('1 月 6 日 09:12')
  })
})

describe('system 提示行', () => {
  const roles = { 9: 'owner', 21: 'admin', 17: 'admin' }
  const group = { ...ctx, roleOf: (id: number) => roles[id as keyof typeof roles] }

  it('照 messages.md 的显示示例，操作人或对象是本人时用“你”', () => {
    const s = (c: Record<string, unknown>) => systemMessageText(c as never, group)
    expect(s({ event: 'group_created', actor_id: 9, user_ids: [12, 21] })).toBe('你创建了群聊')
    expect(s({ event: 'group_created', actor_id: 12, user_ids: [9, 21] })).toBe('赵磊邀请你加入了群聊')
    expect(s({ event: 'members_added', actor_id: 9, user_ids: [12, 31] })).toBe('你邀请赵磊、刘洋加入了群聊')
    expect(s({ event: 'members_added', actor_id: 0, user_ids: [31] })).toBe('刘洋加入了部门群')
    expect(s({ event: 'member_removed', actor_id: 9, user_ids: [31] })).toBe('你将刘洋移出了群聊')
    expect(s({ event: 'member_removed', actor_id: 21, user_ids: [9] })).toBe('李娜将你移出了群聊')
    expect(s({ event: 'member_removed', actor_id: 0, user_ids: [9] })).toBe('你已不在本部门，已离开部门群')
    expect(s({ event: 'member_left', actor_id: 31 })).toBe('刘洋退出了群聊')
    expect(s({ event: 'group_renamed', actor_id: 9, name: '信息技术部' })).toBe('你将群名改为“信息技术部”')
    expect(s({ event: 'group_renamed', actor_id: 0, name: '信息技术部' })).toBe('部门已改名，群名改为“信息技术部”')
    expect(s({ event: 'group_notice', actor_id: 9 })).toBe('你修改了群公告')
    expect(s({ event: 'group_mute_all', actor_id: 21, mute_all: true })).toBe('李娜开启了全员禁言，只有群主和群管理员可以发言')
    expect(s({ event: 'group_mute_all', actor_id: 21 })).toBe('李娜关闭了全员禁言')
    expect(s({ event: 'owner_transferred', actor_id: 9, user_ids: [21] })).toBe('你将群主转让给李娜')
    expect(s({ event: 'owner_transferred', actor_id: 0, user_ids: [21] })).toBe('原群主账号已停用，群主已转给李娜')
    expect(s({ event: 'admins_added', actor_id: 9, user_ids: [17] })).toBe('你将张伟设为群管理员')
    expect(s({ event: 'admins_added', actor_id: 0, user_ids: [17] })).toBe('张伟成为部门管理员，已设为群管理员')
    expect(s({ event: 'admins_removed', actor_id: 12, user_ids: [9] })).toBe('赵磊取消了你的群管理员')
    expect(s({ event: 'group_dissolved', actor_id: 9 })).toBe('你已解散该群')
    expect(s({ event: 'group_dissolved', actor_id: 0 })).toBe('部门已删除，部门群已解散')
    expect(s({ event: 'members_added', actor_id: 99, user_ids: [98] })).toBe('某同事邀请某同事加入了群聊')
  })

  it('人多时只列前三个和总人数，“你”在最前；查不到姓名的不连写“某同事”', () => {
    const range = (n: number, from = 101) => Array.from({ length: n }, (_, i) => from + i)
    const text = (event: string, user_ids: number[], actor_id = 0, known = (id: number) => id < 9000) =>
      systemMessageText({ event, actor_id, user_ids } as never, { meId: 9, nameOf: (id) => (id === 21 ? '李娜' : known(id) ? `甲${id}` : undefined) })
    const added = (ids: number[], known?: (id: number) => boolean) => text('members_added', ids, 0, known)

    expect(added(range(10))).toBe(`${range(10).map((id) => `甲${id}`).join('、')}加入了部门群`)
    expect(added([...range(9), 9])).toBe(`你、${range(9).map((id) => `甲${id}`).join('、')}加入了部门群`)
    expect(added(range(11))).toBe('甲101、甲102、甲103等 11 人加入了部门群')
    expect(added(range(1000))).toBe('甲101、甲102、甲103等 1000 人加入了部门群')
    expect(added([...range(999), 9])).toBe('你、甲101、甲102等 1000 人加入了部门群')

    expect(text('members_added', range(12), 21)).toBe('李娜邀请甲101、甲102、甲103等 12 人加入了群聊')
    expect(text('member_removed', range(200))).toBe('甲101、甲102、甲103等 200 人已离开部门群')
    expect(text('member_removed', [...range(200), 9])).toBe('你已不在本部门，已离开部门群')
    expect(text('member_removed', [...range(11), 9], 21)).toBe('李娜将你、甲101、甲102等 12 人移出了群聊')
    expect(text('admins_added', range(11))).toBe('甲101、甲102、甲103等 11 人成为部门管理员，已设为群管理员')
    expect(text('admins_removed', range(11), 21)).toBe('李娜取消了甲101、甲102、甲103等 11 人的群管理员')

    const nobody = () => false
    expect([added(range(1000), nobody), added(range(2), nobody)]).toEqual(['1000 人加入了部门群', '2 人加入了部门群'])
    expect([added([...range(999), 9], nobody), added([9, 101, 102], nobody)]).toEqual(['你和另外 999 人加入了部门群', '你和另外 2 人加入了部门群'])
    expect(added(range(1000), (id) => id > 1000)).toBe('甲1001、甲1002、甲1003等 1000 人加入了部门群') // 前面的查不到，往后找
    expect([added(range(3), (id) => id !== 102), added(range(3), (id) => id === 102)]).toEqual(['甲101、某同事、甲103加入了部门群', '甲102等 3 人加入了部门群'])
  })

  it('撤回提示：本人、群管理员撤回别人的消息', () => {
    expect(recallText({ sender_id: 9, sender_kind: 'user', recalled: { by: 9, at: '' } }, group)).toBe('你撤回了一条消息')
    expect(recallText({ sender_id: 21, sender_kind: 'user', recalled: { by: 21, at: '' } }, group)).toBe('李娜撤回了一条消息')
    expect(recallText({ sender_id: 31, sender_kind: 'user', recalled: { by: 21, at: '' } }, group)).toBe('李娜（群管理员）撤回了刘洋的一条消息')
    expect(recallText({ sender_id: 9, sender_kind: 'user', recalled: { by: 12, at: '' } }, group)).toBe('赵磊撤回了你的一条消息')
    expect(recallText({ sender_id: 31, sender_kind: 'user', recalled: { by_kind: 'app', by: 5, at: '' } }, group)).toBe('应用撤回了一条消息')
  })

  it('撤回应用、机器人的消息：写登记的名称，不当成同号的人', () => {
    const by21 = { by: 21, at: '' }
    expect(recallText({ sender_id: 9, sender_kind: 'robot', recalled: by21 }, group)).toBe('李娜（群管理员）撤回了机器人的一条消息')
    appNames.app = (id) => (id === 31 ? '运维监控' : undefined)
    appNames.robot = (id) => (id === 9 ? '告警机器人' : undefined)
    try {
      expect(recallText({ sender_id: 9, sender_kind: 'robot', recalled: by21 }, group)).toBe('李娜（群管理员）撤回了告警机器人的一条消息')
      expect(recallText({ sender_id: 31, sender_kind: 'app', recalled: { by: 9, at: '' } }, group)).toMatch(/^你.*撤回了运维监控的一条消息$/)
      expect(recallText({ sender_id: 31, sender_kind: 'app', recalled: { by_kind: 'app', by: 31, at: '' } }, group)).toBe('运维监控撤回了一条消息')
    } finally {
      appNames.app = appNames.robot = undefined
    }
  })
})

describe('权限', () => {
  const base: StoredConversation = { id: 1, type: 'group', name: '群', max_seq: 0, joined_seq: 0, read_seq: 0, unread: 0, pinned: false, muted: false, status: 'active', role: 'member' }

  it('群主、群管理员、普通成员各自能做的（convs.md 角色与权限）', () => {
    const owner = conversationCaps({ ...base, owner_id: 9, role: 'owner' }, 9)
    expect(owner).toMatchObject({ isOwner: true, canRename: true, canRemoveMembers: true, canSetAdmins: true, canTransferOwner: true, canDissolve: true, canLeave: false, canAddMembers: true, canMentionAll: true, canRecallAny: true })
    const admin = conversationCaps({ ...base, owner_id: 12, role: 'admin' }, 9)
    expect(admin).toMatchObject({ isOwner: false, isAdmin: true, canRename: true, canRemoveMembers: true, canSetAdmins: false, canTransferOwner: false, canDissolve: false, canLeave: true })
    const member = conversationCaps({ ...base, owner_id: 12, role: 'member' }, 9)
    expect(member).toMatchObject({ isAdmin: false, canRename: false, canRemoveMembers: false, canAddMembers: true, canMentionAll: false, canLeave: true, canSend: true })
  })

  it('部门群：不能改名、拉人、移人、退群、解散，群公告和全员禁言仍可改', () => {
    const deptAdmin = conversationCaps({ ...base, dept_id: 3, role: 'admin' }, 9)
    expect(deptAdmin).toMatchObject({ isDeptGroup: true, isOwner: false, canRename: false, canAddMembers: false, canRemoveMembers: false, canLeave: false, canDissolve: false, canEditNotice: true, canMuteAll: true })
    const deptMember = conversationCaps({ ...base, dept_id: 3, role: 'member' }, 9)
    expect(deptMember).toMatchObject({ canRename: false, canAddMembers: false, canLeave: false, canMentionAll: false })
  })

  it('不能发消息的原因与提示文字', () => {
    expect(conversationCaps({ ...base, mute_all: true, readonly_reason: 'conv_muted' }, 9).canSend).toBe(false)
    expect(readonlyText('conv_muted')).toBe('全员禁言中，只有群主和群管理员可以发言')
    expect(readonlyText('app_notice')).toContain('不能直接回复')
    expect(conversationCaps({ ...base, status: 'dissolved' }, 9)).toMatchObject({ canSend: false, readonlyReason: 'dissolved', canLeave: false })
    expect(readonlyText('dissolved')).toBe('该群聊已解散')
    expect(readonlyText(undefined)).toBeUndefined()
  })
})

describe('正文切分', () => {
  it('@ 姓名和所有人高亮，网址可点击，其余按纯文本', () => {
    expect(splitText('见 https://im.local/备份_(手册)。(https://im.local/a)').filter((s) => s.type === 'link').map((s) => s.text)).toEqual(['https://im.local/备份_(手册)', 'https://im.local/a'])
    const segments = splitText('@王强 看一下 @所有人 这个 https://im.local/notices/1。', [
      { name: '王强', userId: 9 },
      { name: '所有人', all: true },
    ])
    expect(segments).toEqual([
      { type: 'mention', text: '@王强', userId: 9, all: undefined },
      { type: 'text', text: ' 看一下 ' },
      { type: 'mention', text: '@所有人', userId: undefined, all: true },
      { type: 'text', text: ' 这个 ' },
      { type: 'link', text: 'https://im.local/notices/1', href: 'https://im.local/notices/1' },
      { type: 'text', text: '。' },
    ])
  })

  it('只高亮 mentions 里有的人，姓名长的优先', () => {
    const segments = splitText('@王强强 @王强 @李娜', [{ name: '王强强', userId: 1 }, { name: '王强', userId: 2 }])
    expect(segments.map((s) => s.type === 'text' ? s.text : s.text)).toEqual(['@王强强', ' ', '@王强', ' @李娜'])
    expect(segments[0]).toMatchObject({ type: 'mention', userId: 1 })
    expect(segments[2]).toMatchObject({ type: 'mention', userId: 2 })
  })

  it('@AI 助手 靠 mention_apps 高亮；群里 AI 对本人提问的回答算提醒本人', () => {
    const names = mentionNames({ text: '', mention_apps: [1] }, ctx.nameOf)
    expect(splitText('@AI 助手 哪天发布', names)[0]).toMatchObject({ type: 'mention', text: '@AI 助手', ai: true })
    const answer = { sender_kind: 'app', ai: { reply_to: { msg_id: 'q', seq: 1, sender_id: 9 } } } as unknown as StoredMessage
    expect([answersMe(answer, { type: 'group' }, 9), answersMe(answer, { type: 'group' }, 17), answersMe(answer, { type: 'app' }, 9)]).toEqual([true, false, false])
  })

  it('没有正文：没有片段', () => {
    for (const text of ['', undefined as unknown as string]) expect(splitText(text, [{ name: '王强', userId: 9 }])).toEqual([])
  })

  it('5000 字全是 @、被 @ 的有 500 人：很快切完', () => {
    const people = Array.from({ length: 500 }, (_, i) => ({ name: `王${String.fromCharCode(0x4e00 + i)}`, userId: i + 1 }))
    const start = performance.now()
    expect(splitText('@王一'.repeat(1666), people)).toHaveLength(1666)
    expect(splitText('@'.repeat(5000), people)).toHaveLength(1)
    expect(splitText('https://'.repeat(625), people)).toHaveLength(1)
    expect(performance.now() - start).toBeLessThan(200)
  })

  it('随机的正文和名字：和逐个名字从头找的写法结果一样', () => {
    /** 原来的写法：每切一段，拿每个名字把剩下的从头找一遍，取最靠前的。 */
    const slow = (text: string, mentions: Parameters<typeof splitText>[1] = []) => {
      const named = mentions.filter((m) => !m.all && m.name).sort((a, b) => b.name.length - a.name.length)
      if (mentions.some((m) => m.all)) named.push({ name: '所有人', all: true })
      const out: Array<Record<string, unknown>> = []
      for (let rest = text; rest; ) {
        let best: { index: number; length: number; mention?: (typeof named)[number] } | undefined
        for (const mention of named) {
          const index = rest.indexOf(`@${mention.name}`)
          if (index >= 0 && (!best || index < best.index)) best = { index, length: mention.name.length + 1, mention }
        }
        const link = /https?:\/\/[^\s<>"'`，。；！？、（）【】《》“”]+/.exec(rest)
        if (link && (!best || link.index < best.index)) best = { index: link.index, length: link[0].length }
        if (!best) {
          out.push({ type: 'text', text: rest })
          break
        }
        const { index, length, mention } = best
        if (index) out.push({ type: 'text', text: rest.slice(0, index) })
        const hit = rest.slice(index, index + length)
        if (mention) out.push({ type: 'mention', text: hit, userId: mention.userId, all: mention.all, ai: mention.ai })
        else {
          const url = trimUrl(hit, '。，、；：！？）】》”’,.;:!?]')
          out.push({ type: 'link', text: url, href: url })
          if (url !== hit) out.push({ type: 'text', text: hit.slice(url.length) })
        }
        rest = rest.slice(index + length)
      }
      return out
    }
    let seed = 7
    const pick = <T>(list: readonly T[]): T => list[(seed = (seed * 48271) % 2147483647) % list.length]!
    const PARTS = ['@', '王', '强', '王强', '王强强', '所有人', '所', 'AI 助手', ' ', '，', '.', ')', '(', 'h', 'http', 'https://', 'http://', 'a.b/c', '😀', '\n', '@王强', '@所有人', '[', '$&'] as const
    const NAMES = ['王', '王强', '王强强', '强', '所', '所有人', '所有人甲', 'AI 助手', '[', '$&', '😀', '', 'https://a', '王强 '] as const
    for (let n = 0; n < 5_000; n++) {
      const text = Array.from({ length: pick([0, 1, 5, 20, 40]) }, () => pick(PARTS)).join('')
      const names = Array.from({ length: pick([0, 1, 3, 8]) }, (_, i) => (pick([0, 0, 0, 1]) ? { name: '所有人', all: true } : { name: pick(NAMES), userId: i + 1 }))
      expect(splitText(text, names), JSON.stringify([text, names])).toEqual(slow(text, names))
    }
  })

  it('mentionNames 以 mentions 为准，取不到姓名的人不生成', () => {
    expect(mentionNames({ text: '@x', mentions: [9, 404], mention_all: true }, ctx.nameOf)).toEqual([
      { name: '王强', userId: 9 },
      { name: '所有人', all: true },
    ])
  })
})

describe('已读与消息流行', () => {
  it('应读的人 = 加入序号小于消息序号且不是发送者', () => {
    const members = [
      { user_id: 9, read_seq: 356, joined_seq: 0 },
      { user_id: 21, read_seq: 356, joined_seq: 0 },
      { user_id: 12, read_seq: 340, joined_seq: 0 },
      { user_id: 30, read_seq: 350, joined_seq: 344 },
    ]
    expect(readStats(350, 9, members)).toEqual({ read: [21, 30], unread: [12] })
    expect(readStats(344, 9, members)).toEqual({ read: [21], unread: [12] }) // 30 在 344 加入，这条不算他应读
    expect(readStats(357, 9, members)).toEqual({ read: [], unread: [21, 12, 30] })
  })

  it('跨天插入日期分隔线；recall 事件不单独成行，原消息在原位变成撤回提示', () => {
    const day2 = new Date(2027, 0, 10, 17, 48)
    const original = new Map([['gone', '被撤回的原文']])
    const rows = buildMessageRows(
      [
        text({ text: '昨天的那条' }, { id: 'y', created_at: day2.toISOString() }),
        text({ text: '今天这条' }, { id: 't' }),
        text({ text: 'gone' }, { id: 'gone', sender_id: 9, recalled: { by: 9, at: '' } }),
        text({ event: 'recall', actor_id: 9, msg_id: 'gone' }, { id: 'evt', seq: 2, sender_kind: 'system', sender_id: 0, kind: 'system' }),
        text({ event: 'group_renamed', actor_id: 21, name: '新名字' }, { id: 'evt2', seq: 3, sender_kind: 'system', sender_id: 0, kind: 'system' }),
      ],
      { ...ctx, now: T0, originalText: (id) => original.get(id) },
    )
    expect(rows.map((r) => r.kind)).toEqual(['date', 'message', 'date', 'message', 'system', 'system'])
    expect(rows[0]).toMatchObject({ kind: 'date', label: '昨天' })
    expect(rows[4]).toMatchObject({ kind: 'system', text: '你撤回了一条消息', canReedit: true, originalText: '被撤回的原文' })
    expect(rows[5]).toMatchObject({ kind: 'system', text: '李娜将群名改为“新名字”' })
  })
})

describe('文件大小与图标', () => {
  it('大小：B / KB / MB / GB，没有大小时为空', () => {
    expect(formatFileSize(undefined)).toBe('')
    expect(formatFileSize(0)).toBe('')
    expect(formatFileSize(512)).toBe('512 B')
    expect(formatFileSize(180 * 1024)).toBe('180 KB')
    expect(formatFileSize(180 * 1024 + 1)).toBe('181 KB')
    expect(formatFileSize(1.2 * 1024 * 1024)).toBe('1.2 MB')
    expect(formatFileSize(1024 * 1024)).toBe('1 MB')
    expect(formatFileSize(3 * 1024 * 1024 * 1024)).toBe('3 GB')
  })

  it('图标：Word、Excel、PDF 按扩展名或 MIME 认，其余用扩展名做标签', () => {
    expect(fileBadge('评审意见.docx')).toEqual({ cls: 'doc', label: 'DOC' })
    expect(fileBadge('预算.XLS')).toEqual({ cls: 'xls', label: 'XLS' })
    expect(fileBadge('会议纪要.pdf', 'application/octet-stream')).toEqual({ cls: 'pdf', label: 'PDF' })
    expect(fileBadge('无扩展名', 'application/pdf')).toEqual({ cls: 'pdf', label: 'PDF' })
    expect(fileBadge('方案.pptx')).toEqual({ cls: '', label: 'PPTX' })
    expect(fileBadge('归档.tar.gz')).toEqual({ cls: '', label: 'GZ' })
    expect(fileBadge(undefined)).toEqual({ cls: '', label: 'FILE' })
  })
})
