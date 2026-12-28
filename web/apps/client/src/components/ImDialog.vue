<script setup lang="ts">
/**
 * 确认弹窗与表单弹窗（原型 .scrim.cen > .mdl）：放在 .sheet 里，遮罩只盖住工作区。
 * 标题和底部按钮固定，正文由插槽给出（不写插槽时显示 body 一段话）。
 * 危险操作用 danger：确认按钮是红色实心（只在确认弹窗里用）。
 */
import { nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import ImIcon from './ImIcon.vue'

withDefaults(
  defineProps<{
    title: string
    body?: string
    confirmText?: string
    /** 空字符串：只看一眼的弹窗，不要取消按钮。 */
    cancelText?: string
    danger?: boolean
    /** 确认按钮不可点（表单没填完、正在提交）。 */
    disabled?: boolean
    busy?: boolean
    size?: 'sm' | 'default' | 'lg' | 'xl'
  }>(),
  { body: '', confirmText: '确定', cancelText: '取消', danger: false, disabled: false, busy: false, size: 'default' },
)

const emit = defineEmits<{ confirm: []; cancel: [] }>()

const box = ref<HTMLElement>()

function onKey(e: KeyboardEvent): void {
  if (e.key === 'Escape') {
    e.stopPropagation()
    emit('cancel')
  }
}

/** 打开后焦点在哪：正文里的第一个输入框；没有就是底部的确认按钮，危险操作是取消；都不能点时是弹窗本身。 */
function firstStop(): HTMLElement | undefined {
  const find = (sel: string) => box.value?.querySelector<HTMLElement>(sel)
  return find('.mdb :is(input:not([type=file]), textarea, select):enabled') ?? find('.mdf .btn:not(.btn-dp):is(.btn-p, :has(+ .btn-dp)):enabled') ?? box.value
}

onMounted(() => {
  document.addEventListener('keydown', onKey, true)
  void nextTick(() => firstStop()?.focus())
})

onBeforeUnmount(() => document.removeEventListener('keydown', onKey, true))
</script>

<template>
  <div
    class="scrim cen"
    @pointerdown.self="!busy && emit('cancel')"
  >
    <div
      ref="box"
      class="mdl"
      :class="size !== 'default' ? size : ''"
      role="alertdialog"
      aria-modal="true"
      :aria-label="title"
      tabindex="-1"
    >
      <div class="mdh">
        <h2>{{ title }}</h2>
        <button
          type="button"
          class="ib dlg-close"
          aria-label="关闭"
          :disabled="busy"
          @click="emit('cancel')"
        >
          <ImIcon
            name="close"
            :size="20"
          />
        </button>
      </div>
      <div class="mdb">
        <slot>
          <p class="dlg-text">
            {{ body }}
          </p>
        </slot>
      </div>
      <div class="mdf">
        <button
          v-if="cancelText"
          type="button"
          class="btn"
          :disabled="busy"
          @click="emit('cancel')"
        >
          {{ cancelText }}
        </button>
        <button
          type="button"
          class="btn"
          :class="danger ? 'btn-dp' : 'btn-p'"
          :disabled="disabled || busy"
          @click="emit('confirm')"
        >
          {{ confirmText }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mdl.xl {
  width: 1000px;
}
.dlg-text {
  margin: 0;
  white-space: pre-wrap;
}
</style>
