<script setup lang="ts">
/** 密码输入框，右边的眼睛按钮切换明文（原型登录页、注册页）。 */
import { ref } from 'vue'
import ImIcon from '../components/ImIcon.vue'

defineOptions({ inheritAttrs: false })
defineProps<{ error?: boolean; large?: boolean }>()
const model = defineModel<string>({ required: true })
const shown = ref(false)
</script>

<template>
  <span
    class="ipt ipw pw"
    :class="{ 'ipt-lg': large, 'is-err': error }"
  >
    <input
      v-model="model"
      v-bind="$attrs"
      :type="shown ? 'text' : 'password'"
    >
    <button
      type="button"
      class="ib sm"
      :aria-label="shown ? '隐藏密码' : '显示密码'"
      :title="shown ? '隐藏密码' : '显示密码'"
      :aria-pressed="shown"
      @click="shown = !shown"
    >
      <ImIcon
        :name="shown ? 'eye-off' : 'eye'"
        :size="18"
      />
    </button>
  </span>
</template>

<style scoped>
.pw {
  padding-right: 4px;
}
.pw .ib {
  color: var(--ink3);
}
</style>
