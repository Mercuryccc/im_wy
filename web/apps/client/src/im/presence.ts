/**
 * 在线状态（org.md）：不推送，界面开着时每 60 秒查一次。
 * 组件用 usePresence() 登记要显示的人，登记的人合并后统一查询；没人看时停止刷新。
 */
import { onMounted, onUnmounted, reactive, watch, type Ref } from 'vue'
import type { OrgPresence } from '@im/protocol'
import { im } from '../client'

export const presence = reactive(new Map<number, OrgPresence>())

const REFRESH_MS = 60_000
const watchers = new Set<() => number[]>()
let timer: ReturnType<typeof setInterval> | undefined
let inFlight = false
/** 查询进行中时名单又变了：查完后按新名单再查一次，否则新显示的人要等下一分钟才有状态。 */
let queued = false
/** 查询途中刚设过的：结果里的是设置前的，不用。 */
const fresh = new Set<number>()

/** 刚设好的本人状态。 */
export function putPresence(p: OrgPresence): void {
  fresh.add(p.user_id)
  presence.set(p.user_id, p)
}

export function presenceOf(userId: number): OrgPresence | undefined {
  return presence.get(userId)
}

export function presenceText(userId: number): string {
  const p = presence.get(userId)
  if (!p) return ''
  if (p.status === 'online') return '在线'
  if (p.status === 'offline') return '离线'
  const label = p.status === 'busy' ? '忙碌' : '离开'
  return p.note ? `${label} · ${p.note}` : label
}

/** 状态语气类（设计规范的 .s-*）：在线 ok、离开 warn、忙碌 bad、离线 neu。 */
export function presenceTone(userId: number): string {
  const status = presence.get(userId)?.status
  return status === 'online' ? 's-ok' : status === 'away' ? 's-warn' : status === 'busy' ? 's-bad' : 's-neu'
}

async function refresh(): Promise<void> {
  const ids = [...new Set([...watchers].flatMap((get) => get()))]
  // 服务器不可达时查不到，也不能显示断线前的旧状态
  if (im.state === 'degraded') presence.clear()
  if (!ids.length || im.state === 'anonymous' || im.state === 'degraded') return
  if (inFlight) {
    queued = true
    return
  }
  inFlight = true
  fresh.clear()
  try {
    const items = await im.org.presence(ids)
    for (const item of items) if (!fresh.has(item.user_id)) presence.set(item.user_id, item)
  } catch {
    // 查不到就不显示状态；下一个周期再试
  } finally {
    inFlight = false
    if (queued) {
      queued = false
      void refresh()
    }
  }
}

let stateHooked = false

function sync(): void {
  if (watchers.size && !timer) timer = setInterval(() => void refresh(), REFRESH_MS)
  else if (!watchers.size && timer) {
    clearInterval(timer)
    timer = undefined
  }
  // 挂载时还没登录的话第一次查询会被跳过：上线后补查一次
  if (watchers.size && !stateHooked) {
    stateHooked = true
    im.onStateChange((state) => {
      if (state === 'online' || state === 'resyncing' || state === 'degraded') void refresh()
    })
  }
  void refresh()
}

/** 在组件里登记要显示在线状态的人；名单变化、挂载、上线、60 秒到期时刷新。只能在 setup 里调用。 */
export function usePresence(ids: Ref<number[]> | (() => number[])): void {
  const get = typeof ids === 'function' ? ids : () => ids.value
  onMounted(() => {
    watchers.add(get)
    sync()
  })
  // 人变了（换了部门、通讯录取到）就重查；只是先后变了不查，不然按在线状态排序的名单会查个不停
  watch(() => [...new Set(get())].sort((a, b) => a - b).join(), () => void refresh())
  onUnmounted(() => {
    watchers.delete(get)
    sync()
  })
}
