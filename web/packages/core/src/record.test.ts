import { describe, expect, it } from 'vitest'
import { recordEntries, recordView } from './record'

const item = (sender_name: string, kind: string, content: unknown, more = {}) => ({ sender_kind: 'user', sender_name, kind, content, sent_at: '2026-12-15T02:42:00Z', ...more })
const content = {
  title: '信息技术部的聊天记录',
  items: [
    item('李娜', 'text', { text: '资料在 https://wiki.example.local/a' }),
    item('张伟', 'image', { file: { id: 7, name: '图.png', size: 9 }, width: 30, height: 20 }),
    item('张伟', 'file', { file: { id: 8, name: '方案.docx', size: 9 } }),
    item('李娜', 'chat_record', { title: '李娜和张伟的聊天记录' }),
    item('AI 助手', 'markdown', { title: '标准', text: '每天 400 元' }, { sender_kind: 'app', ai: { model: 'x' } }),
    item('', 'hologram', {}),
  ],
}

describe('聊天记录', () => {
  it('卡片：标题、前 4 条“姓名：摘要”、总条数', () => {
    expect(recordView('chat_record', content)).toEqual({
      title: '信息技术部的聊天记录',
      lines: ['李娜：资料在 https://wiki.example.local/a', '张伟：[图片]', '张伟：[文件] 方案.docx', '李娜：[聊天记录] 李娜和张伟的聊天记录'],
      total: 6,
    })
    expect(recordView('text', { text: '你好' })).toBeUndefined()
    expect(recordView('chat_record', undefined)).toEqual({ title: '聊天记录', lines: [], total: 0 })
  })

  it('点开后：顺序不变，姓名用快照里的，链接能点，图片和文件带文件号', () => {
    const list = recordEntries(content)
    expect(list.map((e) => e.senderName)).toEqual(['李娜', '张伟', '张伟', '李娜', 'AI 助手', '某同事'])
    expect(list[0]!.segments.at(-1)).toMatchObject({ type: 'link', href: 'https://wiki.example.local/a' })
    expect(list[0]!.sentAt).toBe(Date.parse('2026-12-15T02:42:00Z'))
    expect(list.map((e) => e.file?.id)).toEqual([undefined, 7, 8, undefined, undefined, undefined])
  })

  it('问文件库的回答带着出处', () => {
    const sources = [{ no: 1, file_id: 5601, file_name: '差旅费管理办法.pdf', space_id: 1, space_name: '本单位空间', page: 3, snippet: '' }]
    expect(recordEntries({ items: [item('AI 助手', 'markdown', { text: '按标准报销[1]' }, { ai: { sources } }), item('AI 助手', 'markdown', { text: '好' }, { ai: { sources: [] } })] }).map((e) => e.sources)).toEqual([sources, undefined])
  })

  it('嵌套的聊天记录只显示标题；AI 回答显示正文并标明；不认识的类型说明要升级', () => {
    const [, , , nested, ai, unknown] = recordEntries(content)
    expect(nested).toMatchObject({ summary: '[聊天记录] 李娜和张伟的聊天记录', segments: [] })
    expect(ai).toMatchObject({ ai: true, summary: '', segments: [], app: { kind: 'markdown', text: '每天 400 元' } })
    expect(unknown!.summary).toBe('[暂不支持的消息，请升级客户端]')
    expect(recordEntries(null)).toEqual([])
  })
})
