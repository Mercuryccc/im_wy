/**
 * 写作辅助（ai.md「POST /api/v1/ai/writing」）：一次只留一份结果，只推给本机这一个终端。
 * 结果由使用的界面显示，点了“替换”“插入”才放进去；换一次、关掉时没生成完的一起停下，不占着同时进行的名额。
 */
import { computed, onScopeDispose, shallowRef } from 'vue'
import { ApiError, aiEnded, aiModelSource, type AiTask } from '@im/core'
import type { AIWritingRequest } from '@im/protocol'
import { im } from '../client'
import { queueText } from '../chat/rows'
import { aiTasks } from '../im/ai'
import { blockedOffline } from '../im/direct'
import { engine } from '../im/session'
import { refreshAfterRefusal, stopTask } from './chats'

/** 输入框里的一段文字：从哪里开始、是什么；all 是整份草稿，后来接着写的也算改过。 */
export interface TextSpan {
  start: number
  text: string
  all?: boolean
  /** 选中时前面的全部文字，用来认是哪一处。 */
  before?: string
  /** 选中时同样的文字就不止一处。 */
  many?: boolean
}

export interface WritingVM {
  text: string
  /** 排队、正在生成。 */
  status?: string
  problem?: string
  /** 模型来源。 */
  source?: string
  /** 停下的也能用，写明没生成完。 */
  stopped: boolean
  /** 可以放进去了。 */
  ready: boolean
}

/** 中英互译：中文多的翻成英文，其余翻成中文。 */
export function translateTo(text: string): 'zh' | 'en' {
  const han = text.match(/\p{Script=Han}/gu)?.length ?? 0
  return han && han >= (text.match(/[a-z]+/gi)?.length ?? 0) ? 'en' : 'zh'
}

function discardTask(task: AiTask): void {
  if (aiEnded(task)) aiTasks.drop(task.id)
  else void aiTasks.stop(task.id).catch(() => undefined).finally(() => aiTasks.drop(task.id))
}

export function useWriting() {
  const task = shallowRef<AiTask>()
  const last = shallowRef<AIWritingRequest>()
  const refused = shallowRef<string>()
  /** 换了一次、关掉以后，前一次的请求回来不再用。 */
  let turn = 0

  const off = aiTasks.onChange(() => {
    const now = task.value && aiTasks.get(task.value.id)
    if (now) task.value = now
  })

  function discard(): void {
    turn += 1
    if (task.value) discardTask(task.value)
    task.value = last.value = refused.value = undefined
  }

  /** 连不上服务器时不发起，原来的结果不动，返回 undefined。 */
  function run(req: AIWritingRequest): Promise<void> | undefined {
    if (blockedOffline()) return undefined
    discard()
    last.value = req
    return send(req)
  }

  async function send(req: AIWritingRequest): Promise<void> {
    const [mine, epoch] = [turn, engine.epoch]
    try {
      const started = await im.ai.writing(req)
      if (epoch !== engine.epoch) return
      aiTasks.track(started, { feature: 'writing', action: req.action })
      const now = aiTasks.get(started.task_id)!
      if (mine === turn) task.value = now
      else discardTask(now)
    } catch (e) {
      if (epoch !== engine.epoch || mine !== turn) return
      refused.value = e instanceof ApiError && e.msg ? e.msg : '没能发起，请检查网络后再试'
      if (e instanceof ApiError && e.code.startsWith('ai_') && e.code !== 'ai_no_content') refreshAfterRefusal()
    }
  }

  onScopeDispose(() => {
    off()
    discard()
  })

  return {
    run,
    discard,
    /** 同 run。 */
    again: () => (last.value ? run(last.value) : undefined),
    stop: () => task.value && stopTask(task.value.id),
    /** 没发起过时没有。 */
    vm: computed<WritingVM | undefined>(() => {
      if (!last.value) return undefined
      const t = task.value
      const text = t?.text.trim() ?? ''
      const ended = !!t && aiEnded(t)
      const stopped = t?.state === 'stopped'
      const problem = refused.value ?? (t?.state === 'error' ? (t.err?.msg ?? '生成中断，请重试') : ended && !text ? (stopped ? '已停止，还没有生成内容' : '没有生成内容，请重试') : undefined)
      const model = t?.result?.ai.model ?? t?.model
      return {
        text,
        status: problem || ended ? undefined : t?.state === 'queued' ? queueText(t.queuePos, true) : '正在生成…',
        problem,
        source: model && aiModelSource(model),
        stopped: stopped && !!text,
        ready: ended && !problem,
      }
    }),
  }
}
