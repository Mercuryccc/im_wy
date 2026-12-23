/** 2K 布局（规范「分辨率适配」：内容宽 2400 以上）：多显示几列、每页多几行。 */
import { onBeforeUnmount, ref, type Ref } from 'vue'

export function useWide(): Ref<boolean> {
  // jsdom 没有 matchMedia
  const media = typeof window.matchMedia === 'function' ? window.matchMedia('(min-width: 2400px)') : undefined
  const wide = ref(media?.matches ?? false)
  const update = (): void => void (wide.value = media?.matches ?? false)
  media?.addEventListener('change', update)
  onBeforeUnmount(() => media?.removeEventListener('change', update))
  return wide
}
