/** 一条公告的阅读统计：汇总、已读名单、按部门展开的未读名单、提醒未读、撤回。只有发布人用。 */
import { ref, shallowRef, type Ref, type ShallowRef } from 'vue'
import { ApiError, nextRemindAt, noticeErrorText } from '@im/core'
import type { NoticeRecipient, NoticeStats } from '@im/protocol'
import { im } from '../client'
import { setNotice } from './state'

export interface NoticeStatsModel {
  stats: ShallowRef<NoticeStats | undefined>
  error: Ref<string>
  readers: ShallowRef<NoticeRecipient[]>
  readersCursor: Ref<string>
  /** 展开的部门 → 未读的人。 */
  opened: ShallowRef<Map<number, NoticeRecipient[]>>
  /** 刚提醒了多少人；没有提醒过或只是打开页面时为 undefined。 */
  reminded: Ref<number | undefined>
  load: () => Promise<void>
  loadReaders: (more?: boolean) => Promise<void>
  toggleDept: (deptId: number) => Promise<void>
  remind: () => Promise<string | undefined>
  recall: () => Promise<string | undefined>
}

export function useNoticeStats(id: number): NoticeStatsModel {
  const stats = shallowRef<NoticeStats>()
  const error = ref('')
  const readers = shallowRef<NoticeRecipient[]>([])
  const readersCursor = ref('')
  const opened = shallowRef(new Map<number, NoticeRecipient[]>())
  const reminded = ref<number>()

  async function load(): Promise<void> {
    try {
      stats.value = await im.notices.stats(id)
      error.value = ''
    } catch (e) {
      if (!stats.value) error.value = noticeErrorText(e, '阅读统计没有取到')
    }
  }

  async function loadReaders(more = false): Promise<void> {
    try {
      const res = await im.notices.recipients(id, { status: 'read', limit: 50, cursor: more ? readersCursor.value : undefined })
      readers.value = more ? [...readers.value, ...res.items] : res.items
      readersCursor.value = res.next_cursor ?? ''
    } catch {
      /* 保留已经显示的，可以再点 */
    }
  }

  /** 展开或收起一个部门；名单一次取全（每页 200 人）。 */
  async function toggleDept(deptId: number): Promise<void> {
    const next = new Map(opened.value)
    if (next.delete(deptId)) {
      opened.value = next
      return
    }
    const people: NoticeRecipient[] = []
    let cursor: string | undefined
    try {
      do {
        const res = await im.notices.recipients(id, { status: 'unread', dept_id: deptId, limit: 200, cursor })
        people.push(...res.items)
        cursor = res.next_cursor || undefined
      } while (cursor)
    } catch {
      if (!people.length) return
    }
    opened.value = new Map(opened.value).set(deptId, people)
  }

  async function remind(): Promise<string | undefined> {
    try {
      const res = await im.notices.remind(id)
      reminded.value = res.reminded_count
      if (stats.value) stats.value = { ...stats.value, last_reminded_at: res.reminded_at }
      void load()
      return undefined
    } catch (e) {
      const last = e instanceof ApiError && e.code === 'rate_limited' ? e.details.last_reminded_at : undefined
      if (typeof last === 'string' && nextRemindAt(last) && stats.value) {
        // 在别的终端提醒过：按上次的时间显示
        stats.value = { ...stats.value, last_reminded_at: last }
        return '1 小时内已经提醒过'
      }
      return noticeErrorText(e, '没有提醒成功，请重试')
    }
  }

  async function recall(): Promise<string | undefined> {
    try {
      setNotice(await im.notices.recall(id))
      void load()
      return undefined
    } catch (e) {
      return noticeErrorText(e, '没有撤回成功，请重试')
    }
  }

  return { stats, error, readers, readersCursor, opened, reminded, load, loadReaders, toggleDept, remind, recall }
}
