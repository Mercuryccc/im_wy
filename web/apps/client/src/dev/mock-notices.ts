/**
 * 假后端的公告（notices.md、search.md「搜公告」）：固定三条，能列出、打开、标已读和已阅、按标题和正文搜。
 * 不模拟：发布、草稿、撤回、阅读统计、附件、翻页，以及搜索服务不可用。
 */
import type { NoticeSummary, SearchNoticeHit } from '@im/protocol'

type MockNotice = NoticeSummary & { body: string }

const at = (daysAgo: number, h: number, m: number): string => {
  const d = new Date()
  d.setDate(d.getDate() - daysAgo)
  d.setHours(h, m, 0, 0)
  return d.toISOString()
}

function make(id: number, title: string, body: string, daysAgo: number, important: boolean, dept: [number, string], who: [number, string]): MockNotice {
  return {
    id,
    title,
    body,
    summary: body.slice(0, 100),
    important,
    scope_kind: 'all',
    publish_dept: { id: dept[0], name: dept[1] },
    publisher: { id: who[0], display_name: who[1] },
    published_at: at(daysAgo, 9, 10),
    attachment_count: 0,
    // 重要公告先算看过了，免得每次登录都弹窗
    read_at: important ? at(0, 0, 0) : null,
    acked_at: important ? at(0, 0, 0) : null,
  } as unknown as MockNotice
}

const NOTICES: MockNotice[] = [
  make(88, '元旦假期安排及值班要求', '元旦假期为 1 月 1 日至 1 月 3 日，共 3 天。各部门请在放假前安排好值班人员，并关闭不用的设备。', 1, true, [4, '综合办公室'], [21, '李娜']),
  make(87, '新聊天工作台试点说明', '信息技术部先试点新的聊天工作台，试点期间原来的工具照常使用，遇到问题在部门群里反馈。', 3, false, [3, '信息技术部'], [9, '王强']),
  make(86, '机房例行维护', '本周六晚上机房例行维护，值班人员留守，服务会短暂中断。', 6, false, [3, '信息技术部'], [9, '王强']),
]

function mark(text: string, q: string): string | undefined {
  const i = text.toLowerCase().indexOf(q)
  return i < 0 ? undefined : `${text.slice(0, i)}\uE000${text.slice(i, i + q.length)}\uE001${text.slice(i + q.length)}`
}

const json = (body: unknown): Response => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } })

function search(url: URL): Response {
  const q = (url.searchParams.get('q') ?? '').trim().toLowerCase()
  const from = Date.parse(url.searchParams.get('from') ?? '')
  const to = Date.parse(url.searchParams.get('to') ?? '')
  const items: SearchNoticeHit[] = []
  for (const n of NOTICES) {
    const time = Date.parse(n.published_at)
    const title = mark(n.title, q)
    const body = mark(n.body, q)
    if (time < from || time >= to || (!title && !body)) continue
    items.push({ notice_id: n.id, title: n.title, title_highlight: title ?? n.title, body_highlights: body ? [body] : [], publisher_id: n.publisher.id, published_at: n.published_at, important: n.important })
  }
  return json({ items, total: items.length, total_capped: false })
}

/** 不是这几个接口时返回 undefined，交给后面的处理。 */
export function handleNoticeRequest(url: URL, method: string, meId: number): Response | undefined {
  if (url.pathname === '/api/v1/search/notices') return search(url)
  if (url.pathname === '/api/v1/notices' && method === 'GET') {
    const unread = NOTICES.filter((n) => !n.read_at)
    const unacked = NOTICES.filter((n) => n.important && !n.acked_at)
    const filter = url.searchParams.get('filter')
    return json({ items: filter === 'unread' ? unread : filter === 'unacked' ? unacked : NOTICES, unread_count: unread.length, unacked_count: unacked.length })
  }
  const match = /^\/api\/v1\/notices\/(\d+)(\/read|\/ack)?$/.exec(url.pathname)
  const n = NOTICES.find((x) => x.id === Number(match?.[1]))
  if (!match || !n) return undefined
  if (match[2]) {
    n.read_at ??= new Date().toISOString()
    if (match[2] === '/ack') n.acked_at ??= new Date().toISOString()
    return json({ read_at: n.read_at, acked_at: n.acked_at })
  }
  return json({ ...n, body_html: `<p>${n.body}</p>`, attachments: [], is_recipient: true, published_by_me: n.publisher.id === meId, recipient_count: 186 })
}
