<script setup lang="ts" generic="Model extends Record<string, unknown>">
/**
 * 通用表单（后台框架交付项）：el-form 包装——规则校验、提交/取消、提交中禁用。
 * 危险操作在页面的 submit 回调里先 `await confirmDanger(...)` 再执行（见写法文档 §4）。
 */
import { ref } from 'vue'
import type { FormInstance, FormRules } from 'element-plus'

const props = withDefaults(
  defineProps<{
    model: Model
    rules?: FormRules
    labelWidth?: number
    loading?: boolean
    submitText?: string
    cancelText?: string
  }>(),
  { labelWidth: 140, loading: false, submitText: '保存', cancelText: '取消' },
)
const emit = defineEmits<{ submit: []; cancel: [] }>()

const formRef = ref<FormInstance>()

async function onSubmit(): Promise<void> {
  const form = formRef.value
  if (!form) return
  const valid = await form.validate().then(() => true).catch(() => false)
  if (!valid) return
  emit('submit')
}
</script>

<template>
  <el-form
    ref="formRef"
    :model="props.model"
    :rules="props.rules"
    :label-width="props.labelWidth"
    label-position="right"
  >
    <slot />
    <el-form-item>
      <el-button
        type="primary"
        :loading="props.loading"
        @click="onSubmit"
      >
        {{ props.submitText }}
      </el-button>
      <el-button
        :disabled="props.loading"
        @click="emit('cancel')"
      >
        {{ props.cancelText }}
      </el-button>
    </el-form-item>
  </el-form>
</template>
