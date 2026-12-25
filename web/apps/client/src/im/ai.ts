/**
 * AI 助手的公共状态：能不能用、今日额度、可选的模型、正在生成的回答（ai.md「客户端处理」「可用状态、额度与可选模型」）。
 * 登录后由 session.ts 启动；服务器连不上时不发任何 AI 请求。
 */
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { AiTasks, type AiTask, type AskOptions, type OutgoingMessage } from '@im/core'
import { FrameAIDelta, FrameMsgPush, type AIDelta, type AIModelOption, type AIStatusResponse, type Message } from '@im/protocol'
import { im } from '../client'
import { aiMode, kbSpaces, resetAiModes, type AiMode } from './ai-mode'
import { connected, serverDown } from './direct'

/** 状态、可选模型缓存这么久。 */
const CACHE_MS = 60_000

export const aiTasks = new AiTasks({ task: (id) => im.ai.task(id), stop: (id) => im.ai.stop(id) }, () => connected.value)
export const aiTaskList = shallowRef<AiTask[]>([])
export const aiStatus = shallowRef<AIStatusResponse>()
/** 今日额度已用的百分比；还不知道时没有。 */
export const aiQuotaPct = ref<number>()
/** AI 助手的应用 ID；拿到之前 AI 对话按普通应用会话显示。 */
export const aiAppId = ref<number>()
const modelsOf = shallowRef<Partial<Record<AiMode, AIModelOption[]>>>({})
const picks = ref<Partial<Record<AiMode, string>>>({})
/** 现在的模式能选的模型，默认的在最前；还没取到、只有默认的一个时不给选。 */
export const aiModels = computed({
  get: () => modelsOf.value[aiMode.value] ?? [],
  set: (models) => (modelsOf.value = { ...modelsOf.value, [aiMode.value]: models }),
})
/** 现在的模式选了哪个模型；没选用默认的。 */
export const pickedModel = computed({
  get: () => picks.value[aiMode.value],
  set: (id) => (picks.value = { ...picks.value, [aiMode.value]: id }),
})
/** 某种模式选了哪个模型。 */
export const pickOf = (mode: string): string | undefined => picks.value[mode as AiMode]
export const pickedOption = (mode: AiMode): AIModelOption | undefined => modelsOf.value[mode]?.find((m) => m.model_id === picks.value[mode])

let statusAt = 0
let modelsAt = 0
/** 换了账号，路上的请求回来不再写进来。 */
let gen = 0
let offs: Array<() => void> = []
let save: ((appId: number) => void) | undefined

/** isAiConv：是不是本人的 AI 对话。 */
export function startAi(isAiConv: (convId: number) => boolean): void {
  offs = [
    im.onPush((frame) => {
      if (frame.t === FrameAIDelta) aiTasks.push(frame.d as AIDelta)
      if (frame.t !== FrameMsgPush) return
      const { kind, content } = frame.d as { kind?: string; content?: { event?: string; msg_id?: string } }
      if (kind === 'system' && content?.event === 'recall' && content.msg_id) aiTasks.dropAsked(content.msg_id)
    }),
    aiTasks.onChange(() => (aiTaskList.value = aiTasks.list())),
    aiTasks.onQuota((pct, task) => {
      // 群里 @AI 助手的算提问人的额度；总结、写作只推给发起的终端
      const mine = task.replyTo ? task.replyTo.sender_id === im.user?.id : task.feature !== 'chat' || isAiConv(task.convId ?? 0)
      if (!mine) return
      aiQuotaPct.value = pct
      if (pct >= 100) void refreshAi(true)
    }),
  ]
}

export function stopAi(): void {
  gen += 1
  aiTasks.clear()
  for (const off of offs) off()
  offs = []
  save = undefined
  statusAt = modelsAt = 0
  aiTaskList.value = []
  modelsOf.value = {}
  picks.value = {}
  resetAiModes()
  aiStatus.value = aiQuotaPct.value = aiAppId.value = undefined
}

/** 桌面端：应用 ID 存一份在本机，连不上服务器时启动也认得出 AI 对话。 */
export async function keepAiApp(load: () => Promise<unknown>, store: (appId: number) => void): Promise<void> {
  const mine = gen
  save = store
  const saved = await load()
  if (mine === gen && typeof saved === 'number') aiAppId.value ??= saved
}

/** 连上服务器后：断线期间的片段补齐，状态重新取。 */
export function resumeAi(): void {
  aiTasks.resync()
  void refreshAi(true)
}

export async function refreshAi(force = false): Promise<void> {
  if (!connected.value || (!force && Date.now() - statusAt < CACHE_MS)) return
  const mine = gen
  statusAt = Date.now()
  try {
    const res = await im.ai.status()
    if (mine !== gen) return
    aiStatus.value = res
    aiQuotaPct.value = res.quota.used_pct
    aiAppId.value = res.app_id
    save?.(res.app_id)
  } catch {
    if (mine === gen) statusAt = 0 // 没取到：先按上次的，下次再取
  }
}

export async function refreshModels(force = false): Promise<void> {
  if (!connected.value || (!force && Date.now() - modelsAt < CACHE_MS)) return
  const mine = gen
  modelsAt = Date.now()
  try {
    const { items } = await im.ai.models()
    if (mine !== gen) return
    const modes = ['chat', 'kb'] as const
    modelsOf.value = Object.fromEntries(modes.map((mode) => [mode, items.find((f) => f.feature === mode)?.models ?? []]))
    picks.value = Object.fromEntries(modes.map((mode) => [mode, modelsOf.value[mode]!.find((m) => m.model_id === picks.value[mode])?.model_id]))
  } catch {
    if (mine === gen) modelsAt = 0
  }
}

/** 某项能力现在用不了的原因；能用、还不知道时没有。 */
export function aiProblem(feature: string): string | undefined {
  if (serverDown.value) return '恢复连接后可用'
  const status = aiStatus.value
  const one = status?.features.find((f) => f.feature === feature)
  if (!status || one?.available) return undefined
  return one?.msg || status.msg || 'AI 助手暂不可用'
}

/** 界面开着时每分钟看一次还能不能用；群里不能选模型，不用取可选的模型。 */
export function useAiStatus(models = true): void {
  const look = () => {
    void refreshAi()
    if (models) void refreshModels()
  }
  look()
  const timer = setInterval(look, CACHE_MS)
  onScopeDispose(() => clearInterval(timer))
}

/** 提问带的选项：重发的仍按原来的模式和检索范围。没选模型时不带，从首选的开始。was 是重发的提问原来的：没另选时仍用原来的模型，已经不能选的除外——首选可能是公网模型。 */
export function askOptions(was?: AskOptions): AskOptions {
  const mode = was ? (was.kb ? 'kb' : 'chat') : aiMode.value
  const models = modelsOf.value[mode] ?? []
  const old = was?.model_id
  const kept = old && (!models.length || models.some((m) => m.model_id === old)) ? old : undefined
  const model_id = pickOf(mode) ?? kept
  const kb = was ? was.kb : mode === 'kb' ? (kbSpaces.value.length ? { space_ids: [...kbSpaces.value] } : {}) : undefined
  return { ...(model_id && { model_id }), ...(kb && { kb }) }
}

/** 问文件库的提问：写进 AI 对话，任务由这里登记。 */
export async function askKb({ msgId, convId, content, ask }: OutgoingMessage): Promise<Message> {
  const mine = gen
  const spaceIds = ask?.kb?.space_ids
  const res = await im.ai.askKb({
    question: (content as { text: string }).text,
    conv_id: convId,
    msg_id: msgId,
    ...(spaceIds?.length && { space_ids: spaceIds }),
    ...(ask?.model_id && { model_id: ask.model_id }),
  })
  const question = res.question!
  if (mine === gen) aiTasks.track(res, { feature: 'kb', convId, spaceIds, replyTo: { msg_id: msgId, seq: question.seq, sender_id: question.sender_id } })
  return question
}

/** 提问会用的模型：选了的，或默认的。 */
export const chatModel = computed(() => {
  const picked = aiModels.value.find((m) => m.model_id === pickedModel.value) ?? aiModels.value[0]
  return picked ?? aiStatus.value?.features.find((f) => f.feature === aiMode.value)?.model
})

/** 一项能力可能用到第三方公网模型：首选就是，或首选用不了时会改用。 */
export function mayUsePublic(feature: string): boolean {
  const one = aiStatus.value?.features.find((f) => f.feature === feature)
  return !!one && (one.may_use_public || !!one.model?.is_public)
}
export const PUBLIC_NOTE = '内容会脱敏后发给第三方模型'
/** 群里 @AI 助手不能选模型。 */
export const groupMayUsePublic = computed(() => mayUsePublic('chat'))
/** AI 助手页还可能是自己选的。 */
export const chatMayUsePublic = computed(() => mayUsePublic(aiMode.value) || !!chatModel.value?.is_public)
