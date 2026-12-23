<script setup lang="ts" generic="Model extends object">
/**
 * 通用表单（后台框架交付项）：el-form 包装——规则校验、提交/取消、提交中禁用。
 * 危险操作在页面的 submit 回调里先 `await confirmDanger(...)` 再执行（见写法文档 §4）。
 * 放在弹窗、抽屉里时：labelPosition 用 top，actions 传 false，按钮放弹窗底栏，点保存时调 submit()。
 * errors 是接口返回的字段错误（fieldErrors 的结果），显示在对应字段下面。
 */
import { ref, watch } from 'vue'
import type { FormInstance, FormRules } from 'element-plus'

const props = withDefaults(
  defineProps<{
    model: Model
    rules?: FormRules
    labelWidth?: number
    loading?: boolean
    submitText?: string
    cancelText?: string
    labelPosition?: 'right' | 'top'
    actions?: boolean
    errors?: Record<string, string>
  }>(),
  { labelWidth: 140, loading: false, submitText: '保存', cancelText: '取消', labelPosition: 'right', actions: true },
)
const emit = defineEmits<{ submit: []; cancel: [] }>()

const formRef = ref<FormInstance>()

async function onSubmit(): Promise<void> {
  const form = formRef.value
  if (!form) return
  // 先去掉接口给的错误：没有校验规则的字段带着错误再校验，Element Plus 会把它改回打开时的值，刚填的就丢了
  form.clearValidate()
  const valid = await form.validate().then(() => true).catch(() => false)
  if (!valid) return
  emit('submit')
}

watch(
  () => props.errors,
  (errors) => {
    for (const field of formRef.value?.fields ?? []) {
      const msg = errors?.[String(field.prop)]
      if (!msg) continue
      field.validateState = 'error'
      field.validateMessage = msg
    }
  },
  { flush: 'post' },
)

defineExpose({ submit: onSubmit })
</script>

<template>
  <el-form
    ref="formRef"
    :model="props.model"
    :rules="props.rules"
    :label-width="props.labelWidth"
    :label-position="props.labelPosition"
    :require-asterisk-position="props.labelPosition === 'top' ? 'right' : 'left'"
    @submit.prevent="onSubmit"
  >
    <slot />
    <el-form-item v-if="props.actions">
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
