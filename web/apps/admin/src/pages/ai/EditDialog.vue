<script setup lang="ts" generic="T">
/**
 * 编辑用的弹窗：打开时先取最新的，取到以前不显示内容、不能提交；晚到的结果按序号丢掉，没取到就关上，可以再开。
 * save 返回 true 是做完了，关上；返回 false 是还要接着改。抛出的错误交给 fail。
 */
import { ref } from 'vue'
import { failResult } from '../../components/common'

const props = withDefaults(defineProps<{
  title: string
  okText?: string
  /** 还缺内容时不能提交。 */
  off?: boolean
  fetch: () => Promise<T>
  fill: (latest: T) => void
  save: () => Promise<boolean>
  fail: (e: unknown) => void
}>(), { okText: '保存', off: false })

const visible = ref(false)
const loading = ref(false)
const saving = ref(false)
/** 每打开、关上一次加一。 */
let opened = 0

async function show(): Promise<void> {
  const seq = ++opened
  visible.value = loading.value = true
  try {
    const latest = await props.fetch()
    if (seq === opened) props.fill(latest)
  } catch (e) {
    if (seq !== opened) return
    visible.value = false
    failResult(e)
  } finally {
    if (seq === opened) loading.value = false
  }
}
defineExpose({ show })

/** 双击的第二下不算（见按钮）：第一下可能刚说了“别人改过，请核对”，紧跟着就提交等于没有核对。 */
async function submit(): Promise<void> {
  saving.value = true
  try {
    if (await props.save()) visible.value = false
  } catch (e) {
    props.fail(e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="title"
    width="560px"
    align-center
    destroy-on-close
    :close-on-click-modal="false"
    :before-close="(done: () => void) => saving || done()"
    @close="opened++"
  >
    <div
      v-loading="loading"
      class="content"
      :inert="saving || undefined"
    >
      <slot v-if="!loading" />
    </div>
    <template #footer>
      <el-button
        :disabled="saving"
        @click="visible = false"
      >
        取消
      </el-button>
      <el-button
        type="primary"
        :loading="saving"
        :disabled="loading || off"
        @click="(e: MouseEvent) => e.detail > 1 || submit()"
      >
        {{ okText }}
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.content { min-height: 120px; }
</style>
