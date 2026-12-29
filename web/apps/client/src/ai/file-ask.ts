/**
 * 问这份文件（ai.md「POST /api/v1/ai/kb/ask」带 file_id）：只检索正在预览的这个文件，结果只推给本机。
 * 问答只留在面板里，关掉就没有了，没答完的一起停下。每个问题单独回答，不带前面的问答。
 */
import { computed, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { ApiError, aiCaption, aiEnded, previewKind, type AiTask } from '@im/core'
import type { AISource } from '@im/protocol'
import { im } from '../client'
import { queueText } from '../chat/rows'
import { aiProblem, aiStatus, aiTasks } from '../im/ai'
import { blockedOffline } from '../im/direct'
import { engine } from '../im/session'
import { state, target } from '../preview/state'
import { tier } from '../shell/tier'
import { refreshAfterRefusal, stopTask } from './chats'
import { QUESTION_MAX } from './question'

/** 面板开着没有：1K 及以上默认打开，窄窗口点了才打开。 */
export const askOpen = ref(false)
/** 有文字的才进知识库：PDF、Office、纯文本；图片、压缩包、音视频问了一定被拒。 */
const hasText = computed(() => !['none', 'image'].includes(previewKind(target.value?.file.name ?? '')))
/** 文件库里的、能打开的文件才能问。 */
export const askable = computed(() => !!target.value?.library && hasText.value && !['gone', 'none'].includes(state.value.at) && (!!aiStatus.value || !!aiProblem('kb')))
watch(
  () => target.value?.file.id,
  (id) => (askOpen.value = !!id && tier.value !== 'narrow'),
  { flush: 'sync' },
)

interface Item {
  key: number
  question: string
  task?: AiTask
  /** 没被接受的原因。 */
  refused?: string
  /** 再问也一样：文件没有进入知识库。 */
  final?: boolean
}

export interface FileAnswerVM {
  key: number
  question: string
  text: string
  caption: string
  sources: AISource[]
  /** 排队、正在生成。 */
  status?: string
  problem?: string
  /** 没答成，可以再问一次。 */
  retry: boolean
}

function toVM({ key, question, task, refused, final }: Item): FileAnswerVM {
  const ended = !!task && aiEnded(task)
  const text = task?.text.trim() ?? ''
  const ai = task?.result?.ai
  const problem = refused ?? (task?.state === 'error' ? (task.err?.msg ?? '生成中断，请重试') : ended && !text ? (task.state === 'stopped' ? '已停止，还没有生成内容' : '没有生成内容，请重试') : undefined)
  return {
    key,
    question,
    text,
    caption: aiCaption({ finish: ended ? task.state : '', model: ai?.model ?? task?.model }),
    sources: ai?.sources ?? [],
    status: problem || ended ? undefined : task?.state === 'queued' ? queueText(task.queuePos, true) : '正在生成…',
    problem,
    retry: !!problem && !final,
  }
}

export function useFileAsk(fileId: number) {
  const items = shallowRef<Item[]>([])
  let nextKey = 0
  let closed = false

  const patch = (key: number, more: Partial<Item>) => (items.value = items.value.map((i) => (i.key === key ? { ...i, ...more } : i)))
  const off = aiTasks.onChange(() => {
    if (items.value.some((i) => i.task && aiTasks.get(i.task.id) !== i.task)) items.value = items.value.map((i) => ({ ...i, task: (i.task && aiTasks.get(i.task.id)) ?? i.task }))
  })

  /** 答完一个再问下一个，不占着同时进行的名额。 */
  const busy = computed(() => items.value.some((i) => !i.refused && !(i.task && aiEnded(i.task))))

  /** 发起了返回 true；连不上服务器、上一个还没答完时不发起。 */
  function ask(text: string, instead?: number): boolean {
    const question = text.trim()
    if (!question || question.length > QUESTION_MAX || busy.value || blockedOffline()) return false
    const key = nextKey++
    const item = { key, question }
    // 再问一次的留在原来的位置
    items.value = instead === undefined ? [...items.value, item] : items.value.map((i) => (i.key === instead ? item : i))
    void send(key, question)
    return true
  }

  async function send(key: number, question: string): Promise<void> {
    const epoch = engine.epoch
    try {
      const started = await im.ai.askKb({ question, file_id: fileId })
      if (epoch !== engine.epoch) return
      aiTasks.track(started, { feature: 'kb' })
      const task = aiTasks.get(started.task_id)!
      if (closed) discard(task)
      else patch(key, { task })
    } catch (e) {
      if (epoch !== engine.epoch || closed) return
      const code = e instanceof ApiError ? e.code : ''
      patch(key, { refused: e instanceof ApiError && e.msg ? e.msg : '没能发起，请检查网络后再试', final: code === 'ai_kb_not_indexed' && (e as ApiError).details.status !== 'pending' })
      if (code.startsWith('ai_') && code !== 'ai_kb_not_indexed') refreshAfterRefusal()
    }
  }

  function discard(task: AiTask): void {
    if (aiEnded(task)) aiTasks.drop(task.id)
    else void aiTasks.stop(task.id).catch(() => undefined).finally(() => aiTasks.drop(task.id))
  }

  onScopeDispose(() => {
    closed = true
    off()
    for (const { task } of items.value) if (task) discard(task)
  })

  return {
    ask,
    busy,
    answers: computed(() => items.value.map(toVM)),
    again: (key: number) => {
      const item = items.value.find((i) => i.key === key)
      return !!item && ask(item.question, key)
    },
    stop: (key: number) => {
      const task = items.value.find((i) => i.key === key)?.task
      if (task) void stopTask(task.id)
    },
  }
}
