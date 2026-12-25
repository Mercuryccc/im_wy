<script setup lang="ts">
/**
 * 浮层（原型 .menu / .pop 的表面）：贴着触发元素弹出，点外面或按 Esc 关闭。
 * 内容由插槽给出（菜单、已读名单、@ 成员选择、表情面板），尺寸随内容，样式在 styles/base.css。
 * 位置按触发元素实时计算，页面滚动和窗口变化时跟随。
 * 几处共用一个浮层时用 anchor 传触发元素，不放 trigger 插槽；它从页面上没了就关闭。
 */
import { nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    /** 相对触发元素的位置：上方右对齐（菜单）、下方左对齐、上方左对齐、下方右对齐。 */
    placement?: 'top-end' | 'bottom-start' | 'top-start' | 'bottom-end'
    role?: string
    label?: string
    /** 打开后把焦点交给面板里的第一个控件（菜单用）；输入时弹出的选择面板不要抢焦点。 */
    focusOnOpen?: boolean
    /** 触发元素在别的组件里。 */
    anchor?: HTMLElement
  }>(),
  { placement: 'top-end', role: 'dialog', label: undefined, focusOnOpen: false, anchor: undefined },
)
const emit = defineEmits<{ close: [] }>()

const trigger = ref<HTMLElement>()
const panel = ref<HTMLElement>()
const style = reactive({ top: '0px', left: '0px' })

function position(): void {
  if (props.open && props.anchor && !props.anchor.isConnected) return emit('close')
  const t = (props.anchor ?? trigger.value)?.getBoundingClientRect()
  const p = panel.value
  if (!t || !p) return
  const pw = p.offsetWidth
  const ph = p.offsetHeight
  let top = props.placement.startsWith('top') ? t.top - ph - 8 : t.bottom + 8
  const left = Math.max(8, Math.min(props.placement.endsWith('end') ? t.right - pw : t.left, window.innerWidth - pw - 8))
  // 这一侧放不下就换到另一侧；两侧都放不下就贴视口边
  if (top < 8) top = t.bottom + 8
  if (top + ph > window.innerHeight - 8) top = t.top - ph - 8 >= 8 ? t.top - ph - 8 : Math.max(8, window.innerHeight - ph - 8)
  style.top = `${Math.round(top)}px`
  style.left = `${Math.round(left)}px`
}

function onPointerDown(e: Event): void {
  const target = e.target as Node
  if ((props.anchor ?? trigger.value)?.contains(target) || panel.value?.contains(target)) return
  emit('close')
}

function onKey(e: Event): void {
  if ((e as KeyboardEvent).key !== 'Escape') return
  if (props.anchor) e.stopPropagation() // 只收起浮层，下面的抽屉不跟着关
  emit('close')
}

function listen(on: boolean): void {
  const fn = on ? 'addEventListener' : 'removeEventListener'
  document[fn]('pointerdown', onPointerDown, true)
  document[fn]('keydown', onKey)
  window[fn]('scroll', position, true)
  window[fn]('resize', position)
}

watch(
  () => [props.open, props.anchor] as const,
  async ([open]) => {
    listen(open)
    if (!open) return
    await nextTick()
    position()
    if (props.focusOnOpen) panel.value?.querySelector<HTMLElement>('button:not([disabled]), input, [tabindex]')?.focus()
  },
)

onBeforeUnmount(() => listen(false))
defineExpose({ position })
</script>

<template>
  <div
    v-if="$slots.trigger"
    ref="trigger"
    class="im-pop-trigger"
  >
    <slot name="trigger" />
  </div>
  <Teleport to="body">
    <div
      v-if="open"
      ref="panel"
      class="im-pop"
      :role="role"
      :aria-label="label"
      :style="style"
    >
      <slot />
    </div>
  </Teleport>
</template>

<style scoped>
.im-pop-trigger {
  position: relative;
  display: inline-flex;
  flex: none;
}
.im-pop {
  position: fixed;
  z-index: 100;
  max-width: calc(100vw - 16px);
  border-radius: var(--r-menu);
  background: var(--ovl);
  box-shadow: 0 0 0 1px var(--ovl-ln), var(--pop-sh);
}
</style>
