/**
 * AI 助手页用哪种模式提问、问文件库时的检索范围，按对话记（0 是还没提问的新对话），只在内存里。
 * 自己改过、问过的以那时的为准；没有时按以前的提问和回答（ai/chats.ts 的 askedIn），看不出来的是对话、全部空间。
 */
import { computed, shallowRef } from 'vue'

export type AiMode = 'chat' | 'kb'

export interface AskSetting {
  mode: AiMode
  /** 指定的空间；空的是全部有权限的。 */
  spaces: number[]
}

const NONE: AskSetting = { mode: 'chat', spaces: [] }
/** own：自己改过、问过的；ranged：自己选了检索范围，还没用它问过。 */
const settings = shallowRef<ReadonlyMap<number, AskSetting & { own?: boolean; ranged?: boolean }>>(new Map())
const current = shallowRef(0)
const setting = computed((): AskSetting & { ranged?: boolean } => settings.value.get(current.value) ?? NONE)

function put(id: number, s: AskSetting & { ranged?: boolean }, own: boolean, drop?: number): void {
  const next = new Map(settings.value)
  if (drop !== undefined) next.delete(drop)
  settings.value = next.set(id, { ...s, own })
}

export const aiMode = computed({
  get: () => setting.value.mode,
  set: (mode) => put(current.value, { ...setting.value, mode }, true),
})
export const kbSpaces = computed({
  get: () => setting.value.spaces,
  set: (spaces) => put(current.value, { ...setting.value, spaces, ranged: true }, true),
})
/** 自己选了“全部有权限的空间”，和一直没选分开。 */
export const pickedAll = computed(() => setting.value.mode === 'kb' && !!setting.value.ranged && !setting.value.spaces.length)

/** 开着哪个对话；found 是以前用的，资料、消息晚到时会再来一次。新对话接着用刚才的模式，从全部空间开始。 */
export function openAiChat(id: number, found?: AskSetting): void {
  const [moved, mode] = [id !== current.value, aiMode.value]
  current.value = id
  const now = settings.value.get(id)
  if (now?.own) return
  const next = id ? found : moved ? { mode, spaces: [] } : undefined
  if (next && (next.mode !== now?.mode || next.spaces.join() !== now.spaces.join())) put(id, next, false)
}

/** 在一个对话里提问了；was 是提问时开着的，新对话建好后由它接着用。 */
export function keepAsked(was: number, id: number, asked: AskSetting): void {
  put(id, asked, true, was ? undefined : 0)
  if (!was && !current.value) current.value = id
}

export function resetAiModes(): void {
  settings.value = new Map()
  current.value = 0
}
