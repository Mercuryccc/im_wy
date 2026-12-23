<script setup lang="ts">
/**
 * 后台框架布局（后台框架交付项）：侧栏菜单（按角色）+ 顶栏 + 内容区。
 * 菜单配置在 menus.ts；页面本体走 <router-view>。
 */
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '../auth'
import { menusForRoles } from '../menus'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

const groups = computed(() => menusForRoles(auth.identity?.roles ?? []))
const currentTitle = computed(() => (route.meta.title as string | undefined) ?? '')

async function onLogout(): Promise<void> {
  await auth.logout()
  void router.replace('/login')
}
</script>

<template>
  <div class="admin-shell">
    <aside class="sidebar">
      <div class="sidebar-brand">
        局域网聊天工作台<span class="brand-sub">管理后台</span>
      </div>
      <nav class="menu">
        <template
          v-for="g in groups"
          :key="g.title"
        >
          <div class="menu-group">
            {{ g.title }}
          </div>
          <router-link
            v-for="item in g.items"
            :key="item.path"
            :to="item.path"
            class="menu-item"
            :class="{ 'is-active': route.path.startsWith(item.path) }"
          >
            {{ item.title }}
          </router-link>
        </template>
      </nav>
    </aside>
    <div class="main">
      <header class="topbar">
        <span class="topbar-title">{{ currentTitle }}</span>
        <div class="topbar-user">
          <span class="user-name">{{ auth.identity?.display_name }}</span>
          <span class="user-role">{{ auth.isSysadmin ? '系统管理员' : '部门管理员' }}</span>
          <button
            class="logout"
            type="button"
            @click="onLogout"
          >
            退出
          </button>
        </div>
      </header>
      <router-view class="content" />
    </div>
  </div>
</template>

<style scoped>
.admin-shell { display: grid; grid-template-columns: 224px minmax(0, 1fr); min-height: 100vh; background: var(--frame); }
/* 2K 布局（规范「分辨率适配」）：菜单 224 → 240 */
@media (min-width: 2400px) {
  .admin-shell { grid-template-columns: 240px minmax(0, 1fr); }
}
.sidebar { background: var(--side); border-right: 1px solid var(--hl); padding: var(--s4) var(--s2); display: flex; flex-direction: column; gap: var(--s2); }
.sidebar-brand { font-size: 14px; font-weight: 600; padding: 0 var(--s3) var(--s2); color: var(--ink); }
.brand-sub { margin-left: 6px; color: var(--link); font-size: 12px; font-weight: 400; }
.menu { display: flex; flex-direction: column; gap: 2px; }
.menu-group { padding: var(--s3) var(--s3) var(--s1); color: var(--ink3); font-size: 12px; }
.menu-item { display: block; padding: var(--s2) var(--s3); border-radius: var(--r-ctl); color: var(--ink2); font-size: 13px; text-decoration: none; }
.menu-item:hover { background: var(--hv); color: var(--ink); }
.menu-item.is-active { background: var(--bl-bg); color: var(--link); font-weight: 500; }
.main { display: flex; flex-direction: column; min-width: 0; }
.topbar { display: flex; align-items: center; justify-content: space-between; padding: var(--s3) var(--s6); background: var(--sheet); border-bottom: 1px solid var(--sheet-ln); }
.topbar-title { font-size: 15px; font-weight: 600; }
.topbar-user { display: flex; align-items: center; gap: var(--s3); font-size: 13px; }
.user-name { color: var(--ink); }
.user-role { color: var(--ink3); font-size: 12px; }
.logout { border: 1px solid var(--sheet-ln); background: var(--btn); color: var(--ink2); border-radius: var(--r-ctl-sm); height: 28px; padding: 0 var(--s3); font-size: 12px; cursor: pointer; }
.content { flex: 1; min-width: 0; }
</style>
