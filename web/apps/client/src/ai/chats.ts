/** AI 助手页的对话：分组、提问、重新生成、停止、重命名和删除（ai.md「AI 对话」「对话助手」）。 */
import { shallowRef } from 'vue'
import { ApiError, aiEnded, formatClock, formatListTime, messageTime, type StoredConversation, type StoredMessage } from '@im/core'
import { im } from '../client'
import type { AskAgain } from '../chat/rows'
import { aiTaskList, aiTasks, askOptions, pickOf, refreshAi, refreshModels } from '../im/ai'
import { blockedOffline } from '../im/direct'
import { toastError } from '../im/notify'
import { activeConvId, activeMessages, engine, newAiChat, openConversation, rememberOwnText, resend, view } from '../im/session'

export const TITLE_MAX = 30
export const NEW_CHAT_TITLE = '新对话'

export function chatTitle(conv: StoredConversation | undefined): string {
  return conv?.title || NEW_CHAT_TITLE
}

function lastOf(conv: StoredConversation): StoredMessage | undefined {
  return conv.last_msg as StoredMessage | undefined
}

/** 最后一条是 AI 回答时，它是哪种模式。 */
export function chatFeature(conv: StoredConversation | undefined): 'chat' | 'kb' | undefined {
  const feature = conv && lastOf(conv)?.ai?.feature
  return feature === 'chat' || feature === 'kb' ? feature : undefined
}

const FEATURE_NAMES = { chat: '对话', kb: '知识库问答' }

export interface ChatItem {
  conv: StoredConversation
  title: string
  feature: 'chat' | 'kb' | undefined
  /** “对话 · 09:12”。 */
  note: string
}

/** 按最后一条消息的时间分成今天、本周（周一起）、更早；convs 从新到旧。 */
export function groupChats(convs: StoredConversation[], now: number): Array<{ label: string; items: ChatItem[] }> {
  const day = new Date(now)
  day.setHours(0, 0, 0, 0)
  const today = day.getTime()
  const week = new Date(day)
  week.setDate(day.getDate() - ((day.getDay() + 6) % 7))
  const groups = [
    { label: '今天', from: today, items: [] as ChatItem[] },
    { label: '本周', from: week.getTime(), items: [] as ChatItem[] },
    { label: '更早', from: -Infinity, items: [] as ChatItem[] },
  ]
  for (const conv of convs) {
    const last = lastOf(conv)
    const at = last ? messageTime(last) : 0
    const i = groups.findIndex((g) => at >= g.from)
    const feature = chatFeature(conv)
    const time = i === 1 ? `${formatListTime(at, now)} ${formatClock(at)}` : formatListTime(at, now)
    groups[i]!.items.push({ conv, title: chatTitle(conv), feature, note: [feature && FEATURE_NAMES[feature], time].filter(Boolean).join(' · ') })
  }
  return groups.filter((g) => g.items.length)
}

export function featureName(feature: 'chat' | 'kb' | undefined): string {
  return FEATURE_NAMES[feature ?? 'chat']
}

/** 提问；新对话在第一次提问时才建立。没能建立时返回 false，问题还给输入框。 */
export async function ask(text: string): Promise<boolean> {
  const options = askOptions()
  let convId = activeConvId.value
  if (!convId) {
    const [epoch, since] = [engine.epoch, engine.settingsMark]
    try {
      const conv = await im.ai.createChat()
      if (epoch !== engine.epoch) return false
      await engine.putConversation(conv, since)
      convId = conv.id
    } catch (e) {
      if (epoch === engine.epoch) toastError(e, '没能新建对话，请再试一次')
      return false
    }
    // 等的时候去看了别的对话：照样提问，不把人拉回来
    if (!activeConvId.value && view.value === 'ai') void openConversation(convId, 'ai')
  }
  const id = await engine.sendMessage(convId, 'text', { text }, options)
  rememberOwnText(id, text)
  return true
}

/** 重发没发出去的提问。 */
export function resendAsk(msgId: string): void {
  resend(activeConvId.value, msgId, askOptions(activeMessages.value.find((m) => m.id === msgId)?.local?.ask ?? {}))
}

/** 发起时说用不了、模型不能选了：状态和可选的模型重新取。 */
export function refreshAfterRefusal(): void {
  void refreshAi(true)
  void refreshModels(true)
}

/** 正在请求重新生成的提问。 */
const regenerating = shallowRef<ReadonlySet<string>>(new Set())

/** 正在重新生成、正在排队或生成的提问：不能再点“重新生成”。 */
export function busyQuestions(): ReadonlySet<string> {
  return new Set([...regenerating.value, ...aiTaskList.value.flatMap((t) => (!aiEnded(t) && t.replyTo ? [t.replyTo.msg_id] : []))])
}

/** 对一个提问重新生成；failedTask 是没生成成的那一次，由新的代替。 */
export async function regenerate(again: AskAgain, failedTask?: string): Promise<void> {
  if (busyQuestions().has(again.msgId) || blockedOffline()) return
  regenerating.value = new Set([...regenerating.value, again.msgId])
  const [epoch, convId, question] = [engine.epoch, activeConvId.value, activeMessages.value.find((m) => m.id === again.msgId)]
  const model = pickOf(again.feature)
  try {
    const started = await im.ai.regenerate({
      msg_id: again.msgId,
      feature: again.feature,
      ...(again.spaceIds && { space_ids: again.spaceIds }),
      ...(model && { model_id: model }),
    })
    if (epoch !== engine.epoch) return
    if (failedTask) aiTasks.drop(failedTask)
    aiTasks.track(started, { feature: again.feature, convId, spaceIds: again.spaceIds, replyTo: { msg_id: again.msgId, seq: question?.seq ?? 0, sender_id: question?.sender_id ?? 0 } })
  } catch (e) {
    if (epoch !== engine.epoch) return
    toastError(e, '没能重新生成，请再试一次')
    if (e instanceof ApiError && e.code.startsWith('ai_')) refreshAfterRefusal()
  } finally {
    regenerating.value = new Set([...regenerating.value].filter((id) => id !== again.msgId))
  }
}

export async function stopTask(taskId: string): Promise<void> {
  if (blockedOffline()) return
  const epoch = engine.epoch
  try {
    await aiTasks.stop(taskId)
  } catch (e) {
    if (epoch === engine.epoch) toastError(e, '没能停止，请再试一次')
  }
}

export function titleProblem(title: string): string | undefined {
  const n = [...title.trim()].length
  return n === 0 ? '请填写名称' : n > TITLE_MAX ? `最多 ${TITLE_MAX} 个字` : undefined
}

/** 重命名；没保存时返回原因。 */
export async function renameChat(convId: number, title: string): Promise<string | undefined> {
  const [epoch, since] = [engine.epoch, engine.settingsMark]
  try {
    const conv = await im.ai.renameChat(convId, title.trim())
    if (epoch === engine.epoch) await engine.putConversation(conv, since)
    return undefined
  } catch (e) {
    return e instanceof ApiError ? e.msg : '没有保存，请检查网络后再试'
  }
}

export async function removeChat(conv: StoredConversation): Promise<boolean> {
  if (blockedOffline()) return false
  const epoch = engine.epoch
  try {
    await im.ai.removeChat(conv.id)
    if (epoch !== engine.epoch) return true
    // 等的时候可能又写进了消息，按本机最新的序号移除；服务端也会推 conv_settings
    const now = (await engine.getConversation(conv.id)) ?? conv
    if (!now.max_seq) await engine.dropEmptyConversation(conv.id) // 第一个提问就没被接受
    else engine.applyLocalConvSettings(conv.id, { pinned: !!now.pinned, muted: !!now.muted, hidden_seq: now.max_seq })
    if (activeConvId.value === conv.id) newAiChat()
    return true
  } catch (e) {
    if (epoch === engine.epoch) toastError(e, '没有删除，请再试一次')
    return false
  }
}
