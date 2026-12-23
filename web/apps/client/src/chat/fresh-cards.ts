/**
 * 卡片更新的推送可能丢（断线期间更新的不会补推）：每次打开会话、重新连上后，屏幕上的卡片各重新取一次；
 * 滚动到旧卡片时再取那几张（open.md「card_updated」）。
 */
import { onScopeDispose, watch } from 'vue'

/** 滚动停下来再取。 */
const WAIT_MS = 300
/** 没取到、还在屏幕上的卡片：隔这么久再取。 */
const RETRY_MS = 15_000
/** 接口一次最多按 50 个 ID 取。 */
const PAGE = 50

interface Shown {
  convId: number
  online: boolean
  ids: string[]
}

export function useFreshCards(source: () => Shown, refresh: (convId: number, ids: string[]) => Promise<void>): void {
  /** 这次打开会话后已经取过的。 */
  let done = new Set<string>()
  let timer: ReturnType<typeof setTimeout> | undefined
  let shown: Shown | undefined

  function plan(now: Shown, wait: number): void {
    clearTimeout(timer)
    timer = undefined
    if (!now.online || !now.ids.some((id) => !done.has(id))) return
    const mine = done
    timer = setTimeout(() => {
      timer = undefined
      const ids = now.ids.filter((id) => !mine.has(id)).slice(0, PAGE)
      for (const id of ids) mine.add(id)
      refresh(now.convId, ids).catch(() => {
        // 取不到就先显示本机的，再滚动到时或过一会儿重试
        for (const id of ids) mine.delete(id)
        // 等的时候滚动过也算：按现在屏幕上的来。已经有一次在等的，到时会带上没取到的
        if (shown && done === mine && !timer) plan(shown, RETRY_MS)
      })
    }, wait)
  }

  watch(
    source,
    (now) => {
      const was = shown
      // 上传进度等也会让消息行重算：要取的没变就不重新计时，不然一直取不到
      if (was && now.convId === was.convId && now.online === was.online && now.ids.join() === was.ids.join()) return
      shown = now
      if (now.convId !== was?.convId || (now.online && !was.online)) done = new Set()
      plan(now, WAIT_MS)
    },
    { immediate: true },
  )
  onScopeDispose(() => {
    shown = undefined
    clearTimeout(timer)
  })
}
