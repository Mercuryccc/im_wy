/**
 * 卡片更新的推送可能丢（断线期间更新的不会补推）：每次打开会话、重新连上后，屏幕上的卡片各重新取一次；
 * 滚动到旧卡片时再取那几张（open.md「card_updated」）。
 */
import { onScopeDispose, watch } from 'vue'

/** 滚动停下来再取。 */
const WAIT_MS = 300
/** 接口一次最多按 50 个 ID 取。 */
const PAGE = 50

export function useFreshCards(
  source: () => { convId: number; online: boolean; ids: string[] },
  refresh: (convId: number, ids: string[]) => Promise<void>,
): void {
  /** 这次打开会话后已经取过的。 */
  let done = new Set<string>()
  let timer: ReturnType<typeof setTimeout> | undefined

  watch(
    source,
    (now, was) => {
      if (now.convId !== was?.convId || (now.online && !was.online)) done = new Set()
      clearTimeout(timer)
      if (!now.online || !now.ids.some((id) => !done.has(id))) return
      const mine = done
      timer = setTimeout(() => {
        const ids = now.ids.filter((id) => !mine.has(id)).slice(0, PAGE)
        for (const id of ids) mine.add(id)
        refresh(now.convId, ids).catch(() => {
          // 取不到就先显示本机的，再滚动到时重试
          for (const id of ids) mine.delete(id)
        })
      }, WAIT_MS)
    },
    { immediate: true },
  )
  onScopeDispose(() => clearTimeout(timer))
}
