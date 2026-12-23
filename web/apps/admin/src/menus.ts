/**
 * 后台菜单（后台框架与公共组件交付项）。
 *
 * 菜单项 = 路由 + 角色 + 负责交付项：页面本体由开发 A 按交付项实现（本仓库
 * 里是占位路由），A 交付页面后在 router 里把占位组件换成业务页面即可，
 * 菜单不用改。分组、名称、图标照原型后台页面；原型里标 V2 的（审批模板、敏感词与
 * 文件管控、考勤同步）不放进来；原型没画的「操作日志」放在「系统」组。两种角色：sysadmin 看全部；dept_admin 只看「人员与部门」
 * （管辖范围为本部门及下级部门，管理后台与审计模块开头）。
 */
import type { AdminRole } from './auth'

export type MenuIconName = 'pulse' | 'users' | 'eye' | 'screen' | 'apps' | 'shield' | 'spark' | 'book' | 'sliders' | 'server' | 'log'

export interface MenuItem {
  path: string
  /** 菜单和面包屑里的名称；页面自己的标题在 router 的 meta.title，可以更长。 */
  title: string
  icon: MenuIconName
  roles: AdminRole[]
  /** 负责实现的交付项（分支名），页面占位时显示。 */
  deliverable: string
}

export interface MenuGroup {
  /** 空的不显示分组标题（概览单独放在最上面）。 */
  title: string
  items: MenuItem[]
}

export const MENU: MenuGroup[] = [
  {
    title: '',
    items: [
      { path: '/overview', title: '概览与监控', icon: 'pulse', roles: ['sysadmin'], deliverable: 'admin-web-overview' },
    ],
  },
  {
    title: '用户与组织',
    items: [
      { path: '/org/users', title: '人员与部门', icon: 'users', roles: ['sysadmin', 'dept_admin'], deliverable: 'admin-web-org' },
      { path: '/org/visibility', title: '可见性规则', icon: 'eye', roles: ['sysadmin'], deliverable: 'admin-web-org' },
      { path: '/org/devices', title: '登录与终端', icon: 'screen', roles: ['sysadmin'], deliverable: 'admin-web-org' },
    ],
  },
  {
    title: '开放平台',
    items: [
      { path: '/open/apps', title: '应用与机器人', icon: 'apps', roles: ['sysadmin'], deliverable: 'open-web-admin' },
      { path: '/open/sso', title: '统一认证', icon: 'shield', roles: ['sysadmin'], deliverable: 'open-web-admin' },
    ],
  },
  {
    title: 'AI 助手',
    items: [
      { path: '/ai/models', title: '模型与路由', icon: 'spark', roles: ['sysadmin'], deliverable: 'ai-web-admin' },
      { path: '/ai/usage', title: '用量与知识库', icon: 'book', roles: ['sysadmin'], deliverable: 'ai-web-admin' },
    ],
  },
  {
    title: '系统',
    items: [
      { path: '/org/settings', title: '消息与文件设置', icon: 'sliders', roles: ['sysadmin'], deliverable: 'admin-web-org' },
      { path: '/ops/backup', title: '集群与备份', icon: 'server', roles: ['sysadmin'], deliverable: 'admin-web-overview' },
      { path: '/oplog', title: '操作日志', icon: 'log', roles: ['sysadmin'], deliverable: 'admin-web-oplog' },
    ],
  },
]

/** 按角色过滤菜单（dept_admin 只看到人员与部门）。 */
export function menusForRoles(roles: AdminRole[]): MenuGroup[] {
  return MENU.map((g) => ({
    title: g.title,
    items: g.items.filter((i) => i.roles.some((r) => roles.includes(r))),
  })).filter((g) => g.items.length > 0)
}

/** 登录后的首页：本角色菜单里的第一项。 */
export function homePath(roles: AdminRole[]): string {
  return menusForRoles(roles)[0]?.items[0]?.path ?? '/login'
}

/** 地址对应的菜单项（子页面算在上级菜单里）。 */
export function menuEntry(path: string): { group: MenuGroup; item: MenuItem } | undefined {
  for (const group of MENU) {
    const item = group.items.find((i) => path === i.path || path.startsWith(`${i.path}/`))
    if (item) return { group, item }
  }
  return undefined
}
