/**
 * 定时刷新：打开时取一次，之后每隔 ms 取一次；页面切到后台时停下，回来马上取。没有取到的留着上一次的数据。
 * 上一次还没回来时不再定时取，慢一点的结果也用得上；超过 TIMEOUT 没有回应算没有取到。
 */
import { onBeforeUnmount, onMounted, ref, shallowRef, type Ref, type ShallowRef } from 'vue'

/** 比最短的刷新间隔（30 秒）短。 */
const TIMEOUT = 15_000

export interface Polling<T> {
  data: ShallowRef<T | undefined>
  /** 最近一次没有取到。 */
  failed: Ref<boolean>
  /** data 是什么时候取到的。 */
  at: Ref<string | undefined>
  /** 马上取，还没回来的那次不要了。 */
  load: () => Promise<void>
}

export function usePolling<T>(fetch: (signal: AbortSignal) => Promise<T>, ms: number, timeout = TIMEOUT): Polling<T> {
  const data = shallowRef<T>()
  const failed = ref(false)
  const at = ref<string>()
  let running: AbortController | undefined

  async function load(): Promise<void> {
    if (document.hidden) return
    running?.abort()
    const mine = (running = new AbortController())
    // 换登录令牌的那一步不受 signal 控制，所以另外等一个“到时间了”
    const late = new Promise<never>((_, reject) => mine.signal.addEventListener('abort', () => reject(new Error('没有回应'))))
    const timer = setTimeout(() => mine.abort(), timeout)
    try {
      const got = await Promise.race([fetch(mine.signal), late])
      if (mine !== running) return // 又重新取了，用新的
      data.value = got
      at.value = new Date().toISOString()
      failed.value = false
    } catch {
      if (mine === running) failed.value = true
    } finally {
      clearTimeout(timer)
      if (mine === running) running = undefined
    }
  }

  let ticker: ReturnType<typeof setInterval> | undefined
  onMounted(() => {
    void load()
    ticker = setInterval(() => void (running ?? load()), ms)
    document.addEventListener('visibilitychange', load)
  })
  onBeforeUnmount(() => {
    clearInterval(ticker)
    document.removeEventListener('visibilitychange', load)
    const last = running
    running = undefined
    last?.abort()
  })
  return { data, failed, at, load }
}
