/**
 * 会话总结（ai.md「会话总结」）：“总结未读”“总结今天”。
 * 结果只推给本机这一个终端，留在聊天区上方，关掉就没了；可以转发。未读从发起那一刻的已读位置算起，由服务端决定。
 */
import { shallowRef } from 'vue'
import { ApiError, aiCaption, aiEnded, type AiTask } from '@im/core'
import { im } from '../client'
import { queueText } from '../chat/rows'
import { aiTasks } from '../im/ai'
import { blockedOffline } from '../im/direct'
import { toast, toastError } from '../im/notify'
import { convEntries, engine } from '../im/session'
import { refreshAfterRefusal } from './chats'

export type SummaryRange = 'unread' | 'today'

interface Slot {
  range: SummaryRange
  /** 发起时读到哪。 */
  readSeq: number
  /** 最近一次的样子：任务多了会清掉旧的，开着的总结要留着。 */
  task: AiTask
  /** 换账号后不再显示。 */
  epoch: number
}

/** 每个会话最多留一份。 */
const slots = shallowRef<ReadonlyMap<number, Slot>>(new Map())
/** 正在发起的会话和范围。 */
const starting = shallowRef<ReadonlyMap<number, SummaryRange>>(new Map())

aiTasks.onChange(() => {
  const next = new Map(slots.value)
  let changed = false
  for (const [convId, slot] of slots.value) {
    const task = aiTasks.get(slot.task.id)
    if (slot.epoch !== engine.epoch) next.delete(convId)
    else if (task && task !== slot.task) next.set(convId, { ...slot, task })
    else continue
    changed = true
  }
  if (changed) slots.value = next
})

/** 总结一个会话；show 在开始后调用（从会话列表发起时打开它：先打开会变成已读，就没有未读可总结了）。 */
export async function summarize(convId: number, range: SummaryRange, show?: () => unknown): Promise<void> {
  if (blockedOffline()) return
  const now = slots.value.get(convId)
  const going = starting.value.get(convId) ?? (now?.epoch === engine.epoch && !aiEnded(now.task) ? now.range : undefined)
  // 不停掉正在进行的：已读位置往前移了，停了就补不回来；也不打开会话，免得未读变成已读
  if (going && going !== range) return toast(`正在总结${RANGES[going]}，完成后再试`)
  if (going) return starting.value.has(convId) ? undefined : void show?.()
  const [epoch, readSeq] = [engine.epoch, readSeqOf(convId)]
  starting.value = new Map([...starting.value, [convId, range]])
  try {
    const started = await im.ai.summary({ conv_id: convId, range })
    if (epoch !== engine.epoch) return
    closeSummary(convId)
    aiTasks.track(started, { feature: 'summary', convId })
    slots.value = new Map([...slots.value, [convId, { range, readSeq, task: aiTasks.get(started.task_id)!, epoch }]])
    show?.()
  } catch (e) {
    if (epoch !== engine.epoch) return
    toastError(e, '没能总结，请再试一次')
    if (e instanceof ApiError && e.code.startsWith('ai_') && e.code !== 'ai_no_content') refreshAfterRefusal()
  } finally {
    starting.value = new Map([...starting.value].filter(([id]) => id !== convId))
  }
}

export function isStarting(convId: number): boolean {
  return starting.value.has(convId)
}

/** 关掉；还没生成完的一起停下，不占着同时进行的名额。 */
export function closeSummary(convId: number): void {
  const slot = slots.value.get(convId)
  if (!slot) return
  slots.value = new Map([...slots.value].filter(([id]) => id !== convId))
  const { id } = slot.task
  if (aiEnded(slot.task)) aiTasks.drop(id)
  else void aiTasks.stop(id).catch(() => undefined).finally(() => aiTasks.drop(id))
}

export interface SummaryVM {
  taskId: string
  range: SummaryRange
  title: string
  caption: string
  /** 每行一个要点。 */
  lines: string[]
  /** 排队、正在生成。 */
  status?: string
  problem?: string
  /** 没生成成时能怎么重来；换了范围时 note 说明为什么。 */
  retry?: { range: SummaryRange; label: string; note?: string }
  canForward: boolean
}

const RANGES: Record<SummaryRange, string> = { unread: '未读消息', today: '今天的消息' }

/** 会话还有没有未读：照会话列表的数，会话详情里的是打开时的，读过以后不会变。 */
export function hasUnread(convId: number): boolean {
  return !!convEntries.value.find((e) => e.conv.id === convId)?.unread
}

function readSeqOf(convId: number): number {
  return convEntries.value.find((e) => e.conv.id === convId)?.conv.read_seq ?? 0
}

export function summaryOf(convId: number): SummaryVM | undefined {
  const slot = slots.value.get(convId)
  if (!slot || slot.epoch !== engine.epoch) return undefined
  const { range, task } = slot
  const meta = task.result?.ai.summary
  const ended = aiEnded(task)
  const lines = task.text.split('\n').map((l) => l.replace(/^\s*[-*•]\s+/, '').trim()).filter(Boolean)
  const caption = aiCaption({ finish: ended ? task.state : '', model: task.result?.ai.model ?? task.model })
  const problem = task.state === 'error' ? (task.err?.msg ?? '生成中断，请重试') : ended && !lines.length ? (task.state === 'stopped' ? '已停止，还没有生成内容' : '没有生成内容，请重试') : undefined
  return {
    taskId: task.id,
    range,
    title: `${RANGES[range]}总结` + (meta ? `（${meta.msg_count} 条）` : ''),
    caption: ['仅你可见', meta?.truncated && `消息太多，只总结了最近 ${meta.msg_count} 条`, lines.length && caption].filter(Boolean).join(' · '),
    lines,
    status: task.state === 'queued' ? queueText(task.queuePos, true) : ended ? undefined : '正在总结…',
    problem,
    // 打开会话后已读位置往前移了，再按未读总结就漏掉原来那批，哪怕后来又有新的未读；从列表移除的会话取不到已读位置，没有未读就一定总结不了
    retry: !problem ? undefined : range === 'unread' && (!hasUnread(convId) || readSeqOf(convId) > slot.readSeq) ? { range: 'today', label: '总结今天', note: '这些消息已算已读，不能再按未读重新总结' } : { range, label: '重新总结' },
    canForward: ended && task.state !== 'error' && lines.length > 0,
  }
}
