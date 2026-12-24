<script setup lang="ts">
/** 登记新应用：内容和编辑时一样，另外可以自己定 AppID。凭证在响应里只出现一次，交给页面显示。 */
import { ApiError } from '@im/core'
import type { OpenAppCreateResponse } from '@im/protocol'
import { ref } from 'vue'
import { createApp } from '../../api/open'
import { failResult } from '../../components/common'
import type { DeptStore } from '../org/useDepts'
import AppForm from './AppForm.vue'
import { bodyOf, draftOf, problems, saveErrors, tidy, type Problems } from './draft'

defineProps<{ store: DeptStore }>()
const emit = defineEmits<{ created: [res: OpenAppCreateResponse] }>()

const ID_RULE = '3–32 个小写字母、数字或连字符，以字母开头'
const visible = ref(false)
const saving = ref(false)
const draft = ref(draftOf())
const appId = ref('')
const errors = ref<Problems & { app_id?: string }>({})

function show(): void {
  draft.value = draftOf()
  appId.value = ''
  errors.value = {}
  visible.value = true
}
defineExpose({ show, saving })

async function save(): Promise<void> {
  const id = appId.value.trim()
  const { name, scopes, ...rest } = tidy(draft.value)
  errors.value = { ...problems(draft.value), ...(id && !/^[a-z][a-z0-9-]{2,31}$/.test(id) && { app_id: ID_RULE }) }
  if (Object.keys(errors.value).length) return
  saving.value = true
  try {
    emit('created', await createApp({ ...bodyOf(rest), name, scopes, ...(id && { app_id: id }) }))
    visible.value = false
  } catch (e) {
    errors.value = e instanceof ApiError && e.code === 'app_id_taken' ? { app_id: '已经有应用用了这个 AppID，换一个' } : saveErrors(e)
    if (!Object.keys(errors.value).length) failResult(e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <el-drawer
    v-model="visible"
    class="create-app"
    title="登记新应用"
    :close-on-click-modal="false"
    :before-close="(done: () => void) => saving || done()"
    destroy-on-close
  >
    <AppForm
      v-model="draft"
      class="flat"
      :inert="saving || undefined"
      :store="store"
      :errors="errors"
    >
      <template #basic>
        <el-form-item
          label="AppID"
          :error="errors.app_id"
        >
          <el-input
            v-model="appId"
            placeholder="可不填，由系统生成；登记后不能改"
            maxlength="32"
            spellcheck="false"
          />
          <span class="help">{{ ID_RULE }}。开放接口换令牌和 OIDC 的 client_id 都用它。</span>
        </el-form-item>
      </template>
    </AppForm>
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
        @click="save"
      >
        登记
      </el-button>
    </template>
  </el-drawer>
</template>

<style scoped>
.flat :deep(.part) { margin: 0; }
.flat :deep(.part:first-child) { padding-top: 0; border-top: 0; }
.help { margin-top: 4px; font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
