<script setup lang="ts">
/** 机器人的添加和修改表单（原型 GroupSettings「添加机器人」）；地址在添加以后才有，不在这里显示。 */
import { computed, reactive, ref, useId, watch } from 'vue'
import type { Robot } from '@im/protocol'
import ImSeg from '../components/ImSeg.vue'
import { checkDraft, draftOf, type DraftErrors, type RobotDraft } from './robots'

const props = defineProps<{ robot?: Robot; busy: boolean; errors: DraftErrors }>()
const emit = defineEmits<{ submit: [draft: RobotDraft] }>()

const FORMATS = [
  { value: 'native', label: '本系统格式' },
  { value: 'wecom', label: '企业微信' },
  { value: 'dingtalk', label: '钉钉' },
]

const id = useId()
const draft = reactive(draftOf(props.robot))
const mine = ref<DraftErrors>({})
const errors = computed<DraftErrors>(() => ({ ...props.errors, ...mine.value }))
const form = ref<HTMLFormElement>()
// 表单比抽屉高，出错的那一栏可能在看不见的地方
watch(errors, () => form.value?.querySelector<HTMLElement>('.is-err')?.focus(), { flush: 'post' })
const signHint = computed(() => {
  if (draft.sign === !!props.robot?.sign_enabled) return draft.sign ? '' : '启用后，推送时要带签名，算法与钉钉加签相同'
  if (!draft.sign) return '保存后不再校验签名，现在的密钥作废'
  return props.robot ? '保存后显示签名密钥；脚本带上签名之前，推送会被拒绝' : '添加后和地址一起显示签名密钥，算法与钉钉加签相同'
})

function submit(): void {
  mine.value = checkDraft(draft)
  if (!Object.keys(mine.value).length) emit('submit', { ...draft })
}
</script>

<template>
  <form
    ref="form"
    class="rbf"
    @submit.prevent="submit"
  >
    <div class="fld">
      <label
        class="flb"
        :for="`${id}-name`"
      >名称</label>
      <input
        :id="`${id}-name`"
        v-model="draft.name"
        class="ipt"
        :class="{ 'is-err': errors.name }"
        type="text"
        maxlength="16"
        placeholder="例如：告警机器人"
        :disabled="busy"
      >
      <span
        v-if="errors.name"
        class="help errt"
      >{{ errors.name }}</span>
    </div>
    <div class="fld">
      <label
        class="flb"
        :for="`${id}-desc`"
      >说明（选填）</label>
      <input
        :id="`${id}-desc`"
        v-model="draft.desc"
        class="ipt"
        :class="{ 'is-err': errors.desc }"
        type="text"
        maxlength="32"
        placeholder="例如：巡检脚本推送"
        :disabled="busy"
      >
      <span
        v-if="errors.desc"
        class="help errt"
      >{{ errors.desc }}</span>
    </div>
    <div class="fld">
      <span class="flb">兼容格式</span>
      <ImSeg
        v-model="draft.format"
        :options="FORMATS"
        aria-label="兼容格式"
      />
      <span class="help">选企业微信或钉钉格式，原有告警脚本只改地址就能推送。</span>
    </div>
    <div class="fld">
      <label class="ck">
        <input
          v-model="draft.sign"
          type="checkbox"
          :disabled="busy"
        ><i />启用签名校验
      </label>
      <span
        v-if="signHint"
        class="help"
      >{{ signHint }}</span>
    </div>
    <div class="fld">
      <label
        class="flb"
        :for="`${id}-ips`"
      >IP 白名单（选填）</label>
      <textarea
        :id="`${id}-ips`"
        v-model="draft.ips"
        class="ipt num"
        :class="{ 'is-err': errors.ips }"
        rows="2"
        :disabled="busy"
      />
      <span
        class="help"
        :class="{ errt: errors.ips }"
      >{{ errors.ips ?? '只接受这些地址的推送：每行一个 IP 或网段，最多 20 条；不填就不限制。' }}</span>
    </div>
    <slot />
  </form>
</template>

<style scoped>
.rbf {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.fld > .seg,
.fld > .ck {
  align-self: flex-start;
}
.rbf textarea.ipt {
  min-height: 60px;
}
</style>
