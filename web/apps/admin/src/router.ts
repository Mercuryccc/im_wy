/**
 * 后台路由（后台框架交付项）：登录页 + 框架布局 + 各业务页面占位。
 *
 * A 的业务页面交付时：把对应占位路由的 component 换成业务页面组件，
 * meta.title / meta.deliverable 保持不变（页面标题依赖它们；菜单和面包屑的名称在 menus.ts）。
 * 守卫：未登录（无后台角色）→ /login；第一次加载就停在 /login、而登录还有效 → 首页。
 */
import { createRouter, createWebHashHistory, type Router } from 'vue-router'
import { useAuthStore } from './auth'
import AdminLayout from './layouts/AdminLayout.vue'
import { homePath } from './menus'
import DemoPage from './pages/DemoPage.vue'
import LoginPage from './pages/LoginPage.vue'
import PlaceholderPage from './pages/PlaceholderPage.vue'
import ModelsPage from './pages/ai/ModelsPage.vue'
import BackupPage from './pages/ops/BackupPage.vue'
import OverviewPage from './pages/overview/OverviewPage.vue'
import OplogPage from './pages/oplog/OplogPage.vue'
import AppsPage from './pages/open/AppsPage.vue'
import SsoPage from './pages/open/SsoPage.vue'
import UsersPage from './pages/org/UsersPage.vue'
import DevicesPage from './pages/org/DevicesPage.vue'
import SettingsPage from './pages/org/SettingsPage.vue'
import VisibilityPage from './pages/org/VisibilityPage.vue'

/** 首页按角色定：部门管理员看不到概览，进来就是人员与部门。 */
const home = (): string => homePath(useAuthStore().identity?.roles ?? ['sysadmin'])

export function createAdminRouter(): Router {
  const router = createRouter({
    // 页面地址放在 # 后面（与聊天页一致）：后台挂在 /admin/ 下，服务器不用为每个页面配回退
    history: createWebHashHistory(),
    // vue-router 泛型对自定义 emits 组件的推导限制，这里整体断言
    routes: ([
      { path: '/login', component: LoginPage, meta: { public: true } },
      {
        path: '/',
        component: AdminLayout,
        children: [
          { path: '', redirect: home },
          // —— 业务页面占位：A 交付时替换 component（meta 不动）——
          { path: 'overview', component: OverviewPage, meta: { title: '概览与运行监控', deliverable: 'admin-web-overview', roles: ['sysadmin'] } },
          { path: 'org/users', component: UsersPage, meta: { title: '人员与部门', deliverable: 'admin-web-org', roles: ['sysadmin', 'dept_admin'] } },
          { path: 'org/visibility', component: VisibilityPage, meta: { title: '通讯录可见性规则', deliverable: 'admin-web-org', roles: ['sysadmin'] } },
          { path: 'org/devices', component: DevicesPage, meta: { title: '登录与终端管控', deliverable: 'admin-web-org', roles: ['sysadmin'] } },
          { path: 'org/settings', component: SettingsPage, meta: { title: '消息与文件设置', deliverable: 'admin-web-org', roles: ['sysadmin'] } },
          { path: 'oplog', component: OplogPage, props: (to: { query: Record<string, unknown> }) => ({ action: to.query.action }), meta: { title: '操作日志', deliverable: 'admin-web-oplog', roles: ['sysadmin'] } },
          { path: 'ops/backup', component: BackupPage, meta: { title: '集群与备份', deliverable: 'admin-web-overview', roles: ['sysadmin'] } },
          { path: 'open/apps', component: AppsPage, meta: { title: '应用与机器人', deliverable: 'open-web-admin', roles: ['sysadmin'] } },
          { path: 'open/sso', component: SsoPage, meta: { title: '统一认证', deliverable: 'open-web-admin', roles: ['sysadmin'] } },
          { path: 'ai/models', component: ModelsPage, meta: { title: '模型与路由', deliverable: 'ai-web-admin', roles: ['sysadmin'] } },
          { path: 'ai/usage', component: PlaceholderPage, meta: { title: '用量与知识库', deliverable: 'ai-web-admin', roles: ['sysadmin'] } },
          // —— 示例页：C 交付，用全部公共组件 ——
          { path: 'demo', component: DemoPage, meta: { title: '示例页：公共组件用法', roles: ['sysadmin', 'dept_admin'] } },
          { path: ':pathMatch(.*)*', redirect: home },
        ],
      },
    ] as unknown) as Parameters<typeof createRouter>[0]['routes'],
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
  } as any)

  // 权限守卫：未加载会话先加载；无后台角色 → /login；角色不满足 → 回首页
  router.beforeEach(async (to) => {
    const auth = useAuthStore()
    // 刚取过、没连上而转到登录页的，不接着再取一次
    if (!auth.loaded && !(to.meta.public && to.redirectedFrom)) {
      await auth.loadSession()
      // 只在加载时这样做：退出登录是先到登录页再退出，每次都送回首页就退不出去了
      if (to.meta.public && auth.isLoggedIn && auth.hasAdminRole()) return home()
    }
    if (to.meta.public) return true
    if (!auth.isLoggedIn || !auth.hasAdminRole()) return '/login'
    const roles = to.meta.roles as string[] | undefined
    if (roles && !roles.some((r) => auth.identity?.roles.includes(r as never))) return home()
    return true
  })
  return router
}
