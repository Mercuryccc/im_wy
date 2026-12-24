<script setup lang="ts">
/**
 * 我的应用：本系统自带的功能和本人有权登录的接入系统，内容和顺序都以服务端返回的为准。
 * 不能用的应用不做成按钮，说明文字换成原因；降级模式下接入系统和 AI 助手都不能用（workbench.md、ai.md）。
 */
import { computed, reactive } from 'vue'
import { WorkbenchBuiltinAI, WorkbenchBuiltinNotices, WorkbenchBuiltinSpaces, WorkbenchKindSSO, type WorkbenchApp } from '@im/protocol'
import { im } from '../client'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { connection } from '../im/session'
import { unreadCount, unreadKnown } from '../notices/state'
import { openBuiltin, opening, openSystem } from './open'
import { apps, loadApps } from './state'
import WorkbenchCard from './WorkbenchCard.vue'

const isSystem = (app: WorkbenchApp): boolean => app.kind === WorkbenchKindSSO
const hasSystem = computed(() => apps.value.data.items.some(isSystem))
/** 图标加载不出来的接入系统，改用名称首字。 */
const broken = reactive(new Set<number>())

const tiles = computed(() =>
  apps.value.data.items.map((app) => {
    const remote = isSystem(app) || app.key === WorkbenchBuiltinAI
    const reason = !app.available ? app.unavailable_msg || `${app.name}暂不可用` : remote && connection.value === 'degraded' ? '恢复连接后可用' : ''
    const busy = isSystem(app) && opening.has(app.app_id ?? 0)
    return {
      app,
      key: app.key ?? `app-${app.app_id}`,
      reason,
      busy,
      // 公告的未读数随时会变，和导航栏用同一个；还没取到时先用服务端随应用给的
      badge: app.key === WorkbenchBuiltinNotices && unreadKnown.value ? unreadCount.value : app.badge,
      desc: reason || (busy ? '正在打开…' : (app.desc ?? (isSystem(app) ? '单位系统' : ''))),
      icon: isSystem(app) && !broken.has(app.app_id ?? 0) ? im.workbench.iconUrl(app) : undefined,
    }
  }),
)

function open(app: WorkbenchApp): void {
  if (isSystem(app)) void openSystem(app)
  else openBuiltin(app.key)
}
</script>

<template>
  <WorkbenchCard
    title="我的应用"
    :sub="hasSystem ? '本系统自带的功能和你可以登录的单位系统' : '本系统自带的功能'"
    :status="apps.status"
    @retry="loadApps"
  >
    <div class="agrid">
      <component
        :is="t.reason ? 'div' : 'button'"
        v-for="t in tiles"
        :key="t.key"
        :type="t.reason ? undefined : 'button'"
        class="app"
        :class="{ off: t.reason }"
        :aria-busy="t.busy || undefined"
        :title="t.app.name"
        v-on="t.reason ? {} : { click: () => open(t.app) }"
      >
        <span class="api">
          <img
            v-if="t.icon"
            class="sq pic"
            :src="t.icon"
            alt=""
            @error="broken.add(t.app.app_id ?? 0)"
          >
          <span
            v-else-if="t.app.key === WorkbenchBuiltinSpaces"
            class="sq fic"
            aria-hidden="true"
          ><ImIcon
            name="files"
            :size="24"
          /></span>
          <ImFace
            v-else
            :name="t.app.name"
            :size="48"
            :shape="t.app.key === WorkbenchBuiltinAI ? 'ai' : 'square'"
            aria-hidden="true"
          />
          <span
            v-if="t.badge"
            class="bdg num"
            :aria-label="`${t.badge} 条未读`"
          >{{ t.badge > 99 ? '99+' : t.badge }}</span>
        </span>
        <span class="apt"><b class="ell">{{ t.app.name }}</b><small :class="{ ell: !t.reason }">{{ t.desc }}</small></span>
      </component>
    </div>
    <p
      v-if="hasSystem"
      class="foot"
    >
      <ImIcon
        name="info"
        :size="14"
      />
      <span v-if="apps.data.passwordless_enabled">点开单位系统会自动登录。如果打开后仍要输入密码，是登录码已过期，回到这里再点一次即可。</span>
      <span v-else>从工作台免密打开已关闭，打开单位系统后要输入工号和密码。</span>
    </p>
  </WorkbenchCard>
</template>

<style scoped>
.agrid {
  padding: 0 12px 12px;
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  grid-auto-rows: minmax(124px, auto);
  gap: 4px 8px;
}
.app {
  min-width: 0;
  padding: 12px 8px;
  border: 0;
  border-radius: var(--r-card);
  background: none;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  text-align: center;
  color: var(--ink);
}
button.app:hover {
  background: var(--hv);
}
.app.off b {
  color: var(--ink2);
}
.app.off .sq {
  opacity: 0.5;
}
.api {
  position: relative;
  display: flex;
}
.pic,
.fic {
  width: 48px;
  height: 48px;
}
.pic {
  object-fit: cover;
}
.fic {
  background: var(--av-9);
}
.api .bdg {
  position: absolute;
  top: -6px;
  right: -8px;
  box-shadow: 0 0 0 2px var(--card);
}
.apt {
  max-width: 100%;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.apt b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
}
.apt small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.foot {
  margin: 0;
  padding: 10px 20px 14px;
  border-top: 1px solid var(--hl);
  display: flex;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.foot svg {
  flex: none;
  margin-top: 2px;
}
</style>
