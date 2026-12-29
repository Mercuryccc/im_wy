/**
 * 搜索结果区的提示：某一类结果处在什么状态、该显示什么话（原型 Search 的空态，search.md 的错误表）。
 * 纯函数，不依赖 Vue；SearchPane 据此渲染，界面单测直接测这里。
 */
import type { SearchBucket } from '@im/core'

/** empty 空态（图标 + 标题 + 说明）· loading 搜索中 · warn / bad / info 提示条（同 .note 的语气） */
export type NoticeKind = 'empty' | 'loading' | 'warn' | 'bad' | 'info'

export interface Notice {
  kind: NoticeKind
  title: string
  text: string
  /** 再搜一次可能就好了：旁边给“重试”。 */
  retry?: boolean
}

/** “结果过多”时服务端建议加的筛选（details.suggest：conv_id、sender_id、time）换成界面上的说法。 */
const SUGGESTIONS: Record<string, string> = { conv_id: '限定会话', sender_id: '选择发送人', time: '缩短时间范围' }

const LOADING: Notice = { kind: 'loading', title: '正在搜索…', text: '' }

const EMPTY: Record<'messages' | 'files' | 'spaces', (keyword: string) => Notice> = {
  messages: (k) => ({ kind: 'empty', title: '没有找到消息', text: `没有找到包含“${k}”的消息，换个关键词，或者放宽时间和发送人的限制` }),
  files: (k) => ({ kind: 'empty', title: '没有找到聊天文件', text: `没有找到文件名或正文包含“${k}”的聊天文件` }),
  spaces: (k) => ({ kind: 'empty', title: '没有找到文件库文件', text: `没有找到文件名或正文包含“${k}”的文件库文件` }),
}

/**
 * 公告的提示。公告只在服务端搜，搜索服务不可用时没有退路，桌面端本机也没有存，所以这几种情况单独说清楚；
 * 其余和别的几类一样。byName 是筛选里选了发送人：接口没有这个条件，不查公告。
 */
export function noticeHitsNotice(bucket: SearchBucket<unknown>, keyword: string, offline: boolean, byName: boolean): Notice | undefined {
  if (byName) return { kind: 'info', title: '选了发送人时不搜公告', text: '把“发送人”改回“全部”再看' }
  if (offline && bucket.status !== 'ready') return { kind: 'bad', title: '连不上服务器，现在不能搜公告', text: '公告只在服务器上搜，恢复连接后再试' }
  switch (bucket.status) {
    // 刚清掉发送人、下一轮还没发出
    case 'idle':
      return LOADING
    case 'unavailable':
      return { kind: 'bad', title: '搜索服务暂不可用', text: '现在不能搜公告，可以到工作台的公告栏里翻看', retry: true }
    case 'too-broad':
      return { kind: 'warn', title: '结果过多，请缩小范围', text: '可以缩短时间范围，或者换个更具体的关键词' }
    case 'ready':
      return bucket.items.length ? undefined : { kind: 'empty', title: '没有找到公告', text: `没有找到标题或正文包含“${keyword}”的公告，换个关键词，或者放宽时间` }
    default:
      return bucketNotice(bucket, keyword, false, 'messages')
  }
}

function suggestText(suggest: string[]): string {
  const parts = suggest.map((s) => SUGGESTIONS[s]).filter(Boolean)
  return parts.length ? `可以${parts.join('、')}` : '可以限定会话、发送人或时间'
}

/**
 * 一类结果的提示：ready 且有结果时返回 undefined（直接列结果）；其余状态各有各的话。
 * scoped 是会话内搜索：全局搜索的服务不可用时，会话内搜索还能用，提示里指一条路。
 */
export function bucketNotice(
  bucket: SearchBucket<unknown>,
  keyword: string,
  scoped: boolean,
  what: 'messages' | 'files' | 'spaces',
): Notice | undefined {
  switch (bucket.status) {
    case 'loading':
      return LOADING
    case 'too-broad':
      return { kind: 'warn', title: '结果过多，请缩小范围', text: suggestText(bucket.suggest) }
    case 'unavailable':
      return {
        kind: 'bad',
        title: '搜索服务暂不可用',
        text: scoped ? '' : '会话内搜索仍然可用：在上方把“会话”限定到一个会话再搜',
        retry: true,
      }
    case 'rate-limited':
      return { kind: 'warn', title: '搜索过于频繁', text: '稍等一下再搜', retry: true }
    case 'not-member':
      return { kind: 'info', title: '只能搜索你参与的会话', text: '' }
    case 'failed':
      // 原因就是这句话本身（调度器没拿到原因时是“搜索没有完成，请稍后再试”），不再套一层标题
      return { kind: 'bad', title: bucket.error || '搜索没有完成，请稍后再试', text: '', retry: true }
    case 'ready':
      return bucket.items.length ? undefined : EMPTY[what](keyword)
    default:
      return undefined
  }
}

/**
 * 文件页签（聊天文件、文件库文件两组）的提示：两组都列结果时返回 undefined，各列各的；
 * 只有一组有结果时提示另一组；都没有结果时合成一条（搜索中只说一次，出错的那组优先）。
 * spaces 不传表示会话内搜索，只搜聊天文件。
 */
export function filesNotice(
  chat: SearchBucket<unknown>,
  spaces: SearchBucket<unknown> | undefined,
  keyword: string,
  scoped: boolean,
): Notice | undefined {
  const chatNotice = bucketNotice(chat, keyword, scoped, 'files')
  if (!chatNotice || (spaces && !bucketNotice(spaces, keyword, scoped, 'spaces'))) return undefined
  if (chatNotice.kind === 'loading') return LOADING
  if (spaces) {
    if (spaces.status === 'loading') return LOADING
    if (chatNotice.kind === 'empty') {
      const spaceNotice = bucketNotice(spaces, keyword, scoped, 'spaces')
      if (spaceNotice && spaceNotice.kind !== 'empty') return spaceNotice
    }
    if (chatNotice.kind === 'empty') return { kind: 'empty', title: '没有找到文件', text: `没有找到文件名或正文包含“${keyword}”的文件` }
  }
  return chatNotice
}

/** 还没开始搜：关键词为空，或者超过了 100 个字。可以搜时返回 undefined。 */
export function idleNotice(keyword: string, scoped: boolean, convTitle: string, tab: 'messages' | 'files' | 'people' | 'notices'): Notice | undefined {
  const trimmed = keyword.trim()
  if (!trimmed) {
    if (tab === 'people') return { kind: 'empty', title: '搜索联系人和群', text: '输入姓名、拼音、工号或群名' }
    if (tab === 'notices') return { kind: 'empty', title: '搜索公告', text: '输入标题或正文里的字，可以按时间筛选' }
    return {
      kind: 'empty',
      title: scoped ? `在“${convTitle}”里搜索` : '搜索聊天记录和文件',
      text: scoped ? '输入关键词，可以按发送人和时间筛选' : '输入关键词，可以按会话、发送人和时间筛选',
    }
  }
  const length = [...trimmed].length
  return length > 100 ? { kind: 'warn', title: '关键词最多 100 个字', text: `现在有 ${length} 个字，删短一些再搜` } : undefined
}

/** 桌面端服务端这次搜不了、显示的是本机结果时，说明原因。 */
const FALLBACK_REASON: Partial<Record<SearchBucket<unknown>['status'], string>> = {
  unavailable: '搜索服务暂不可用',
  'rate-limited': '搜索过于频繁',
  failed: '服务端这次没有搜完',
}

/**
 * 结果上方的说明：会话内搜索时服务端退回了 MySQL（degraded），只搜了这个会话最近 1 万条消息（search.md）；
 * 桌面端服务端搜不了（fallback）时，列的只是本机已缓存的记录。
 */
export function degradedNotice(bucket: SearchBucket<unknown>): Notice | undefined {
  if (bucket.status !== 'ready') return undefined
  if (bucket.fallback) return { kind: 'info', title: '只显示了本机已缓存的记录', text: FALLBACK_REASON[bucket.fallback] ?? '' }
  return bucket.degraded ? { kind: 'info', title: '搜索服务暂不可用', text: '只搜索了这个会话最近 1 万条消息' } : undefined
}
