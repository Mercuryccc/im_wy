/** 定时刷新：打开时取一次，之后每隔 ms 取一次；页面切到后台时停下，回来马上取。没有取到的留着上一次的数据。 */
import { onBeforeUnmount, onMounted, ref, shallowRef, type Ref, type ShallowRef } from 'vue'

export interface Polling<T> {
  data: ShallowRef<T | undefined>
  /** 最近一次没有取到。 */
  failed: Ref<boolean>
  load: () => Promise<void>
}

export function usePolling<T>(fetch: () => Promise<T>, ms: number): Polling<T> {
  const data = shallowRef<T>()
  const failed = ref(false)
  let latest = 0

  async function load(): Promise<void> {
    if (document.hidden) return
    const seq = ++latest
    try {
      const got = await fetch()
      if (seq !== latest) return // 后来又取了一次，用新的
      data.value = got
      failed.value = false
    } catch {
      if (seq === latest) failed.value = true
    }
  }

  let timer: ReturnType<typeof setInterval> | undefined
  onMounted(() => {
    void load()
    timer = setInterval(load, ms)
    document.addEventListener('visibilitychange', load)
  })
  onBeforeUnmount(() => {
    latest++
    clearInterval(timer)
    document.removeEventListener('visibilitychange', load)
  })
  return { data, failed, load }
}
