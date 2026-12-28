/**
 * 滚到顶时向上翻历史；内容不满一屏时没法滚，直接往前取，直到满一屏或没有更早的。没连上、没取到都不等于没有更早的：停在最顶上时再往上滚没有滚动事件，
 * 所以恢复连接后、或隔一会，还停在顶上就自己再取。
 */
import { onScopeDispose, watch } from 'vue'

/** 没取到时隔这么久再试；这期间接着滚也不发请求。 */
const RETRY_MS = 5_000

export interface OlderOptions {
  source: () => { convId: number; online: boolean }
  hasOlder: () => boolean
  /** 取一页，返回是否取到了。 */
  load: () => Promise<boolean>
  atTop: () => boolean
  /** 连接还在却没取到：提示一次，取到之前不重复。 */
  failed: () => void
}

/** 返回滚到顶时调用的函数；不满一屏时也调它，short 传 true。 */
export function useOlder(o: OlderOptions): (short?: boolean) => void {
  let loading = false
  /** 取的时候新的一页已经排好，还是不满一屏：取完接着取。 */
  let more = false
  /** 想翻、还没翻成。 */
  let wanted = false
  let told = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let convId = o.source().convId

  async function reach(short = false): Promise<void> {
    if (!o.hasOlder()) return
    wanted = true
    if (loading && short) more = true
    if (loading || timer || !o.source().online) return
    const mine = convId
    loading = true
    more = false
    const ok = await o.load().catch(() => false)
    loading = false
    if (mine !== convId) return again() // 等的时候换了会话，在那边也滚到了顶
    if (ok) {
      wanted = told = false
      return more ? reach(true) : undefined
    }
    if (!o.source().online) return
    if (!told) o.failed()
    told = true
    timer = setTimeout(() => {
      timer = undefined
      again()
    }, RETRY_MS)
  }

  const again = () => void (wanted && o.atTop() && reach())
  const stop = () => {
    clearTimeout(timer)
    timer = undefined
  }

  watch(
    () => ({ ...o.source() }),
    (now) => {
      if (now.convId !== convId) {
        convId = now.convId
        wanted = told = false
        stop()
      } else if (now.online) {
        stop()
        again()
      }
    },
  )
  onScopeDispose(() => {
    convId = -1
    stop()
  })
  return (short) => void reach(short)
}
