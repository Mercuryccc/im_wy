<script setup lang="ts">
/** 统一认证（原型 AdminDirSync；接口 docs/api/http/apps.md「统一认证设置」），只有系统管理员能进。 */
import type { SSOOverview } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { getSSO } from '../../api/open'
import { AdminCard, AdminPage, NoteBar, StatusTag, failResult } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { copyText } from '../../copy'
import LoginCard from './LoginCard.vue'
import MoreLink from './MoreLink.vue'
import SsoApps from './SsoApps.vue'
import SsoKeys from './SsoKeys.vue'
import SsoSession from './SsoSession.vue'

const data = ref<SSOOverview>()
const loading = ref(false)
const addresses = computed(() => data.value && [
  { label: 'OIDC 发现地址', text: data.value.discovery_url },
  { label: 'CAS 地址', text: data.value.cas_url },
  { label: '签发方（issuer）', text: data.value.issuer },
])

async function load(): Promise<void> {
  loading.value = true
  try {
    data.value = await getSSO()
  } catch (e) {
    failResult(e)
  } finally {
    loading.value = false
  }
}
onMounted(load)
</script>

<template>
  <AdminPage
    title="统一认证"
    desc="本系统就是单位的统一认证：其他内网系统用本系统账号单点登录。在这里设置登录会话和签名密钥，查看接入的系统和登录记录。"
  >
    <AdminCard v-if="!data">
      <div
        v-loading="loading"
        class="empty"
      >
        <template v-if="!loading">
          统一认证的设置没有取到
          <el-button @click="load">
            重新加载
          </el-button>
        </template>
      </div>
    </AdminCard>
    <template v-else>
      <AdminCard
        title="协议与地址"
        sub="接入系统按 OIDC 或 CAS 跳转到本系统登录"
        padded
      >
        <template #head>
          <StatusTag
            kind="ok"
            text="运行中"
          />
        </template>
        <div class="addresses">
          <div
            v-for="a in addresses"
            :key="a.label"
          >
            <span>{{ a.label }}</span>
            <p>
              <code>{{ a.text }}</code>
              <el-button
                text
                class="copy"
                :aria-label="`复制${a.label}`"
                @click="copyText(a.text, a.label)"
              >
                <MenuIcon
                  name="copy"
                  :size="14"
                />
              </el-button>
            </p>
          </div>
        </div>
      </AdminCard>
      <div class="cols">
        <div class="stack">
          <SsoSession
            :settings="data.settings"
            @changed="(now) => (data = now)"
          />
          <AdminCard
            title="账号与组织来源"
            sub="只在本系统维护"
            padded
          >
            <template #head>
              <MoreLink to="/org/users">
                人员与部门
              </MoreLink>
            </template>
            <p class="source">
              人员和部门在“人员与部门”页新建和编辑，也可以用 Excel 模板批量导入；自助注册的账号经管理员审核后加入。接入系统登录时拿到的是本系统的工号、姓名和部门；账号停用后，它的单点登录会话立即结束。
            </p>
            <NoteBar>暂不对接人事系统和 AD/LDAP。</NoteBar>
          </AdminCard>
        </div>
        <div class="stack">
          <SsoKeys
            :keys="data.keys"
            @changed="(keys) => (data = { ...data!, keys })"
            @stale="load"
          />
          <LoginCard
            :today="data.today"
            :apps="data.apps"
          />
        </div>
      </div>
      <SsoApps :apps="data.apps" />
    </template>
  </AdminPage>
</template>

<style scoped>
.empty { min-height: 160px; display: flex; align-items: center; justify-content: center; gap: 12px; color: var(--ink3); }
.addresses { display: grid; grid-template-columns: 1.6fr 1fr 1fr; gap: 16px; }
.addresses > div { min-width: 0; }
.addresses span { font-size: 13px; line-height: 20px; font-weight: 500; color: var(--ink2); }
.addresses p { margin: 6px 0 0; min-height: 32px; padding: 0 4px 0 12px; display: flex; align-items: center; gap: 8px; border-radius: var(--r-ctl); background: var(--gs); }
.addresses code { flex: 1; min-width: 0; font-family: 'Cascadia Mono', Consolas, monospace; font-size: 13px; line-height: 20px; overflow-wrap: anywhere; }
.copy { width: 28px; height: 28px; padding: 0; }
.cols { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 24px; align-items: start; }
.stack { display: grid; gap: 24px; }
.source { margin: 0 0 16px; font-size: 14px; line-height: 22px; color: var(--ink2); }
@media (max-width: 1365px) {
  .addresses, .cols { grid-template-columns: minmax(0, 1fr); }
}
</style>
