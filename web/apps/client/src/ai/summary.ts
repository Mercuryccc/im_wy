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
import { toastError } from '../im/notify'
import { engine } from '../im/session'
import { refreshAfterRefusal } from './chats'

export type SummaryRange = 'unread' | 'today'

interface Slot {
  range: SummaryRange
  /** 最近一次的样子：任务多了会清掉旧的，开着的总结要留着。 */
  task: AiTask
  /** 换账号后不再显示。 */
  epoch: number
}

/** 每个会话最多留一份。 */
const slots = shallowRef<ReadonlyMap<number, Slot>>(new Map())
const starting = shallowRef<ReadonlySet<number>>(new Set())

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
  if (starting.value.has(convId) || blockedOffline()) return
  const now = slots.value.get(convId)
  if (now?.epoch === engine.epoch && !aiEnded(now.task)) return void show?.()
  const epoch = engine.epoch
  starting.value = new Set([...starting.value, convId])
  try {
    const started = await im.ai.summary({ conv_id: convId, range })
    if (epoch !== engine.epoch) return
    closeSummary(convId)
    aiTasks.track(started, { feature: 'summary', convId })
    slots.value = new Map([...slots.value, [convId, { range, task: aiTasks.get(started.task_id)!, epoch }]])
    show?.()
  } catch (e) {
    if (epoch !== engine.epoch) return
    toastError(e, '没能总结，请再试一次')
    if (e instanceof ApiError && e.code.startsWith('ai_') && e.code !== 'ai_no_content') refreshAfterRefusal()
  } finally {
    starting.value = new Set([...starting.value].filter((id) => id !== convId))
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
  canForward: boolean
}

const TITLES: Record<SummaryRange, string> = { unread: '未读消息总结', today: '今天的消息总结' }

export function summaryOf(convId: number): SummaryVM | undefined {
  const slot = slots.value.get(convId)
  if (!slot || slot.epoch !== engine.epoch) return undefined
  const { range, task } = slot
  const meta = task.result?.ai.summary
  const ended = aiEnded(task)
  const lines = task.text.split('\n').map((l) => l.replace(/^\s*[-*•]\s+/, '').trim()).filter(Boolean)
  const caption = aiCaption({ finish: ended ? task.state : '', model: task.result?.ai.model ?? task.model })
  return {
    taskId: task.id,
    range,
    title: TITLES[range] + (meta ? `（${meta.msg_count} 条）` : ''),
    caption: ['仅你可见', meta?.truncated && `消息太多，只总结了最近 ${meta.msg_count} 条`, lines.length && caption].filter(Boolean).join(' · '),
    lines,
    status: task.state === 'queued' ? queueText(task.queuePos, true) : ended ? undefined : '正在总结…',
    problem: task.state === 'error' ? (task.err?.msg ?? '生成中断，请重试') : ended && !lines.length ? (task.state === 'stopped' ? '已停止，还没有生成内容' : '没有生成内容，请重试') : undefined,
    canForward: ended && task.state !== 'error' && lines.length > 0,
  }
}
