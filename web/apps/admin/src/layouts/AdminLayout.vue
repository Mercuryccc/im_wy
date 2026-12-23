<script setup lang="ts">
/**
 * 后台框架布局（后台框架交付项），照原型后台页面的外框：
 * 页头（标识、面包屑、主备状态、返回工作台、深浅色、账号菜单）+ 左侧菜单（按角色）+ 工作区。
 * 菜单配置在 menus.ts；页面本体走 <router-view>，放在工作区里滚动。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { MonitorCluster } from '@im/protocol'
import { ImAvatar, ImThemeToggle } from '@im/ui'
import { version } from '../../package.json'
import logo from '../assets/logo.svg'
import { useAuthStore } from '../auth'
import { adminClient } from '../client'
import { clusterBadge } from '../cluster'
import MenuIcon from '../components/MenuIcon.vue'
import { menuEntry, menusForRoles } from '../menus'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const groups = computed(() => menusForRoles(auth.identity?.roles ?? []))
const current = computed(() => menuEntry(route.path))
/** 面包屑：分组 › 菜单名；不在菜单里的页面用页面标题。 */
const crumbs = computed(() => [current.value?.group.title, current.value?.item.title ?? (route.meta.title as string | undefined)].filter(Boolean) as string[])

// ---- 主备状态：只有系统管理员能查，每分钟取一次 ----

const cluster = shallowRef<MonitorCluster>()
const clusterAsked = ref(false)
const badge = computed(() => clusterBadge(cluster.value))

async function loadCluster(): Promise<void> {
  if (document.hidden) return
  try {
    cluster.value = await adminClient.rest.get<MonitorCluster>('/admin/cluster')
  } catch {
    cluster.value = undefined
  }
  clusterAsked.value = true
}

let timer: ReturnType<typeof setInterval> | undefined
onMounted(() => {
  document.addEventListener('pointerdown', onOutside)
  if (!auth.isSysadmin) return
  void loadCluster()
  timer = setInterval(loadCluster, 60_000)
  document.addEventListener('visibilitychange', loadCluster)
})
onBeforeUnmount(() => {
  clearInterval(timer)
  document.removeEventListener('pointerdown', onOutside)
  document.removeEventListener('visibilitychange', loadCluster)
})

// ---- 账号菜单 ----

const menuOpen = ref(false)
const userBox = ref<HTMLElement>()
watch(() => route.path, () => (menuOpen.value = false))

function onOutside(e: PointerEvent): void {
  if (!userBox.value?.contains(e.target as Node)) menuOpen.value = false
}

async function toggleMenu(): Promise<void> {
  menuOpen.value = !menuOpen.value
  await nextTick()
  if (menuOpen.value) userBox.value?.querySelector<HTMLElement>('[role=menuitem]')?.focus()
}

function closeMenu(): void {
  if (!menuOpen.value) return
  menuOpen.value = false
  userBox.value?.querySelector<HTMLElement>('.user')?.focus()
}

/** 先离开页面再退出：有初始密码没保存时会先问，点“取消”留下来，登录要还在。 */
async function onLogout(): Promise<void> {
  if (await router.replace('/login')) return
  await auth.logout()
}
</script>

<template>
  <div class="admin-shell">
    <header class="topbar">
      <span class="brand"><img
        :src="logo"
        width="28"
        height="28"
        alt=""
      >管理后台</span>
      <nav
        class="crumb"
        aria-label="面包屑"
      >
        <router-link to="/">
          管理后台
        </router-link>
        <template
          v-for="(c, i) in crumbs"
          :key="i"
        >
          <MenuIcon
            name="chevron-right"
            :size="12"
          />
          <span :aria-current="i === crumbs.length - 1 ? 'page' : undefined">{{ c }}</span>
        </template>
      </nav>
      <div class="top-right">
        <span
          v-if="auth.isSysadmin && clusterAsked"
          class="cluster"
          :class="`is-${badge.kind}`"
          :title="cluster?.issues?.join('；')"
        ><i />{{ badge.text }}</span>
        <a
          class="back"
          href="/#/workbench"
        ><MenuIcon
          name="back"
          :size="14"
        />返回工作台</a>
        <ImThemeToggle />
        <span
          class="vl"
          aria-hidden="true"
        />
        <div
          ref="userBox"
          class="user-box"
          @keydown.esc="closeMenu"
        >
          <button
            type="button"
            class="user"
            aria-haspopup="menu"
            :aria-expanded="menuOpen"
            @click="toggleMenu"
          >
            <ImAvatar
              :name="auth.identity?.display_name ?? ''"
              :size="28"
            />
            <span class="user-name">{{ auth.identity?.display_name }}</span>
            <small>{{ auth.isSysadmin ? '系统管理员' : '部门管理员' }}</small>
            <MenuIcon
              name="chevron-down"
              :size="14"
            />
          </button>
          <div
            v-if="menuOpen"
            class="user-menu"
            role="menu"
          >
            <button
              type="button"
              role="menuitem"
              @click="onLogout"
            >
              <MenuIcon
                name="logout"
                :size="16"
              />退出登录
            </button>
          </div>
        </div>
      </div>
    </header>
    <div class="body">
      <nav
        class="sidebar"
        aria-label="后台菜单"
      >
        <template
          v-for="g in groups"
          :key="g.title"
        >
          <span
            v-if="g.title"
            class="menu-group"
          >{{ g.title }}</span>
          <router-link
            v-for="item in g.items"
            :key="item.path"
            :to="item.path"
            class="menu-item"
            :aria-current="current?.item.path === item.path ? 'page' : undefined"
          >
            <MenuIcon :name="item.icon" />{{ item.title }}
          </router-link>
        </template>
        <div class="version">
          V{{ version }}
        </div>
      </nav>
      <main class="sheet">
        <router-view />
      </main>
    </div>
  </div>
</template>

<style scoped>
.admin-shell { --nav-w: 224px; --pad: 32px; height: 100vh; display: flex; flex-direction: column; overflow: hidden; background: var(--frame); }
/* 2K 布局（规范「分辨率适配」）：菜单 224 → 240，页面左右边距 32 → 40 */
@media (min-width: 2400px) {
  .admin-shell { --nav-w: 240px; --pad: 40px; }
}
.topbar { flex: 0 0 56px; display: grid; grid-template-columns: var(--nav-w) minmax(0, 1fr) auto; align-items: center; }
.brand { display: flex; align-items: center; gap: 10px; padding-left: 20px; font-size: 16px; line-height: 24px; font-weight: 700; letter-spacing: .02em; white-space: nowrap; }
.crumb { min-width: 0; padding-left: var(--pad); display: flex; align-items: center; gap: 6px; font-size: 13px; line-height: 20px; color: var(--ink3); white-space: nowrap; }
.crumb a { color: inherit; text-decoration: none; line-height: 28px; }
.crumb a:hover { color: var(--ink); }
.crumb [aria-current] { overflow: hidden; text-overflow: ellipsis; color: var(--ink); font-weight: 500; }
.top-right { display: flex; align-items: center; gap: 12px; padding-right: 16px; }
.cluster { display: flex; align-items: center; gap: 8px; padding-right: 4px; font-size: 12px; line-height: 18px; color: var(--ink3); white-space: nowrap; }
.cluster i { flex: none; width: 6px; height: 6px; border-radius: 50%; background: var(--neu); box-shadow: 0 0 0 3px var(--neu-bg); }
.cluster.is-ok i { background: var(--ok); box-shadow: 0 0 0 3px var(--ok-ring); }
.cluster.is-info i { background: var(--info); box-shadow: 0 0 0 3px var(--info-bg); }
.cluster.is-warn i { background: var(--warn); box-shadow: 0 0 0 3px var(--warn-bg); }
.cluster.is-bad i { background: var(--bad); box-shadow: 0 0 0 3px var(--bad-bg); }
.cluster.is-warn { color: var(--warn-tx); }
.cluster.is-bad { color: var(--bad-tx); }
.back { height: 28px; padding: 0 10px; border-radius: var(--r-ctl-sm); display: inline-flex; align-items: center; gap: 6px; font-size: 12px; line-height: 20px; color: var(--ink2); text-decoration: none; white-space: nowrap; }
.back:hover, .user:hover { background: var(--hv); }
.vl { width: 1px; height: 20px; background: var(--hl); }
.user-box { position: relative; }
.user { height: 36px; padding: 0 4px; border: 0; border-radius: var(--r-ctl); background: none; display: flex; align-items: center; gap: 8px; font: inherit; font-size: 13px; line-height: 20px; color: var(--ink); white-space: nowrap; cursor: pointer; }
.user small { font-size: 12px; color: var(--ink3); }
.user svg { color: var(--ink3); }
.user-menu { position: absolute; top: 40px; right: 0; z-index: 30; min-width: 168px; padding: 4px; border-radius: var(--r-menu); background: var(--ovl); box-shadow: 0 0 0 1px var(--ovl-ln), var(--pop-sh); }
.user-menu button { width: 100%; height: 36px; padding: 0 12px; border: 0; border-radius: var(--r-ctl-sm); background: none; display: flex; align-items: center; gap: 8px; font: inherit; font-size: 13px; color: var(--ink); cursor: pointer; }
.user-menu button:hover { background: var(--hv); }
.user-menu svg { color: var(--ink3); }
.body { flex: 1; min-height: 0; display: flex; }
.sidebar { flex: 0 0 var(--nav-w); min-height: 0; overflow: auto; padding: 4px 12px 16px; display: flex; flex-direction: column; gap: 2px; }
.menu-group { padding: 20px 12px 6px; font-size: 12px; line-height: 18px; font-weight: 500; letter-spacing: .08em; color: var(--ink3); }
.menu-item { flex: none; height: 40px; padding: 0 12px; border-radius: var(--r-menu); display: flex; align-items: center; gap: 12px; font-size: 14px; line-height: 22px; color: var(--ink2); text-decoration: none; white-space: nowrap; }
.menu-item:hover { background: var(--hv); }
.menu-item[aria-current] { background: var(--pill); color: var(--on-pill); font-weight: 500; box-shadow: var(--pill-sh); }
.version { margin-top: auto; padding: 16px 12px 0; font-size: 12px; line-height: 18px; color: var(--ink3); font-variant-numeric: tabular-nums; }
.sheet { flex: 1; min-width: 0; min-height: 0; overflow: auto; margin: 0 8px 8px 0; border-radius: var(--r-sheet); background: var(--sheet); box-shadow: 0 0 0 1px var(--sheet-ln), var(--sheet-sh); }
/* 矮窗口（1280×720）：菜单收紧一点，全部菜单不用滚动就能看到 */
@media (max-height: 800px) {
  .menu-group { padding-top: 10px; padding-bottom: 4px; }
  .menu-item { height: 36px; }
  .version { padding-top: 8px; }
}
</style>
