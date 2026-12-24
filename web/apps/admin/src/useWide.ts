/** 按窗口宽度换布局（规范「分辨率适配」）；写在样式里的断点改不了的才用，例如表格显示哪几列。 */
import { onBeforeUnmount, ref, type Ref } from 'vue'

export function useMedia(query: string): Ref<boolean> {
  // jsdom 没有 matchMedia
  const media = typeof window.matchMedia === 'function' ? window.matchMedia(query) : undefined
  const on = ref(media?.matches ?? false)
  const update = (): void => void (on.value = media?.matches ?? false)
  media?.addEventListener('change', update)
  onBeforeUnmount(() => media?.removeEventListener('change', update))
  return on
}

/** 2K 布局（内容宽 2400 以上）：多显示几列、每页多几行。 */
export const useWide = (): Ref<boolean> => useMedia('(min-width: 2400px)')
