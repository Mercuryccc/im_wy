<script setup lang="ts">
/** 应用的可填内容（原型 AdminApps 右边卡片的“允许它做什么”“范围与登录”）：编辑和登记新应用共用。 */
import type { DeptRef } from '@im/protocol'
import { watch } from 'vue'
import { NoteBar, SegButtons } from '../../components/common'
import DeptPicker from '../org/DeptPicker.vue'
import PeoplePicker from '../org/PeoplePicker.vue'
import type { DeptStore } from '../org/useDepts'
import { SCOPES } from './apps'
import { FIELD_NAMES as NAMES, hasSSO, hasServer, type Draft, type Problems } from './draft'
import GroupPicker from './GroupPicker.vue'

defineProps<{ store: DeptStore; errors: Problems; known?: DeptRef[] }>()
const d = defineModel<Draft>({ required: true })

const PROTOCOLS = [{ key: 'oidc', label: 'OIDC' }, { key: 'cas', label: 'CAS' }]
const RANGES = [{ key: true, label: '全部人员' }, { key: false, label: '指定范围' }]
watch(() => hasSSO(d.value), (on) => {
  if (on && !d.value.sso_protocol) d.value.sso_protocol = 'oidc'
})
</script>

<template>
  <el-form
    label-position="top"
    require-asterisk-position="right"
    @submit.prevent
  >
    <div class="part">
      <h3>基本信息</h3>
      <div class="two">
        <el-form-item
          :label="NAMES.name"
          required
          :error="errors.name"
        >
          <el-input
            v-model="d.name"
            placeholder="例如 巡检脚本"
            maxlength="32"
          />
        </el-form-item>
        <el-form-item
          :label="NAMES.contact"
          :error="errors.contact"
        >
          <el-input
            v-model="d.contact"
            placeholder="部门和联系人"
            maxlength="64"
          />
        </el-form-item>
      </div>
      <el-form-item
        :label="NAMES.desc"
        :error="errors.desc"
      >
        <el-input
          v-model="d.desc"
          placeholder="员工在应用信息里看到的说明"
          maxlength="64"
        />
      </el-form-item>
      <slot name="basic" />
    </div>
    <div class="part">
      <h3>{{ NAMES.scopes }}</h3>
      <el-form-item :error="errors.scopes">
        <el-checkbox-group
          v-model="d.scopes"
          class="scopes"
          :aria-label="NAMES.scopes"
        >
          <el-checkbox
            v-for="s in SCOPES"
            :key="s.key"
            :value="s.key"
          >
            {{ s.label }}
          </el-checkbox>
        </el-checkbox-group>
      </el-form-item>
      <el-form-item
        v-if="d.scopes.includes('msg:send')"
        :label="NAMES.group_ids"
        :error="errors.group_ids"
      >
        <GroupPicker
          v-model="d.group_ids"
          :label="NAMES.group_ids"
        />
        <span class="help">不选就只能发给个人；能发给哪些人由“对谁可见”决定。</span>
      </el-form-item>
    </div>
    <div class="part">
      <h3>范围与登录</h3>
      <el-form-item
        :label="NAMES.visible_scope"
        required
        :error="errors.visible_scope"
      >
        <div class="scope">
          <SegButtons
            v-model="d.visible_scope.all"
            :options="RANGES"
            :label="NAMES.visible_scope"
          />
          <template v-if="!d.visible_scope.all">
            <DeptPicker
              v-model="d.visible_scope.dept_ids"
              :store="store"
              :known="known"
              multiple
              placeholder="选择部门，含下级部门"
              label="可见的部门"
            />
            <PeoplePicker
              v-model="d.visible_scope.users"
              label="可见的人员"
              placeholder="另外指定人员：输入姓名或工号"
            />
          </template>
        </div>
      </el-form-item>
      <el-form-item
        :label="NAMES.ip_allowlist"
        :required="hasServer(d)"
        :error="errors.ip_allowlist"
      >
        <el-input
          v-model="d.ip_allowlist"
          type="textarea"
          class="mono"
          :autosize="{ minRows: 1, maxRows: 8 }"
          :aria-label="NAMES.ip_allowlist"
          placeholder="每行一个，例如 10.10.2.0/24"
          spellcheck="false"
        />
      </el-form-item>
      <!-- 去掉了单点登录，但地址写得不对：显示出来才能改 -->
      <template v-if="hasSSO(d) || errors.redirect_uris || errors.logout_url || errors.home_url">
        <el-form-item
          :label="NAMES.sso_protocol"
          :error="errors.sso_protocol || errors.oidc_public_client"
        >
          <div class="proto">
            <SegButtons
              v-model="d.sso_protocol"
              :options="PROTOCOLS"
              :label="NAMES.sso_protocol"
            />
            <el-checkbox
              v-if="d.sso_protocol === 'oidc'"
              v-model="d.oidc_public_client"
            >
              对方没有后端（不用 Secret，必须用 PKCE）
            </el-checkbox>
          </div>
        </el-form-item>
        <el-form-item
          :label="NAMES.redirect_uris"
          required
          :error="errors.redirect_uris"
        >
          <el-input
            v-model="d.redirect_uris"
            type="textarea"
            class="mono"
            :autosize="{ minRows: 1, maxRows: 10 }"
            :aria-label="NAMES.redirect_uris"
            placeholder="每行一个，以 https:// 开头"
            spellcheck="false"
          />
        </el-form-item>
        <el-form-item
          v-for="f in (['logout_url', 'home_url'] as const)"
          :key="f"
          :label="NAMES[f]"
          :error="errors[f]"
        >
          <el-input
            v-model="d[f]"
            class="mono"
            :placeholder="f === 'home_url' ? '填了就出现在员工的工作台上' : '不填就不通知对方退出'"
            spellcheck="false"
          />
        </el-form-item>
      </template>
      <NoteBar>
        开放接口用 AppID 和 Secret 换取访问令牌；开启单点登录后，登录只会跳回这里登记的地址，授权码 5 分钟内有效、只能用一次。应用收不到别人之间的聊天。
      </NoteBar>
    </div>
  </el-form>
</template>

<style scoped>
.part { margin: 0 20px; padding: 12px 0 16px; border-top: 1px solid var(--hl); }
h3 { margin: 0 0 12px; font-size: 12px; line-height: 20px; font-weight: 500; letter-spacing: .04em; color: var(--ink3); }
.part :deep(.el-form-item) { margin-bottom: 16px; }
.part > .el-form-item:last-child { margin-bottom: 0; }
.two { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 16px; }
.scopes { display: grid; }
.scopes :deep(.el-checkbox) { height: 32px; margin: 0; }
.scope { width: 100%; display: grid; gap: 8px; justify-items: start; }
.proto { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; }
.help { font-size: 12px; line-height: 18px; color: var(--ink3); margin-top: 4px; }
.mono :deep(:is(textarea, input)) { font-family: 'Cascadia Mono', Consolas, 'Microsoft YaHei', monospace; font-size: 13px; line-height: 20px; }
.mono :deep(textarea) { padding-block: 7px; resize: none; }
</style>
