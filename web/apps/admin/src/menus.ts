/**
 * 后台菜单（后台框架与公共组件交付项）。
 *
 * 菜单项 = 路由 + 角色 + 负责交付项：页面本体由开发 A 按交付项实现（本仓库
 * 里是占位路由），A 交付页面后在 router 里把占位组件换成业务页面即可，
 * 菜单不用改。两种角色：sysadmin 看全部；dept_admin 只看「人员与部门」
 * （管辖范围为本部门及下级部门，管理后台与审计模块开头）。
 */
import type { AdminRole } from './auth'

export interface MenuItem {
  path: string
  title: string
  roles: AdminRole[]
  /** 负责实现的交付项（分支名），页面占位时显示。 */
  deliverable: string
}

export interface MenuGroup {
  title: string
  items: MenuItem[]
}

export const MENU: MenuGroup[] = [
  {
    title: '概览',
    items: [
      { path: '/overview', title: '概览与运行监控', roles: ['sysadmin'], deliverable: 'admin-web-overview' },
    ],
  },
  {
    title: '组织管理',
    items: [
      { path: '/org/users', title: '人员与部门', roles: ['sysadmin', 'dept_admin'], deliverable: 'admin-web-org' },
      { path: '/org/visibility', title: '通讯录可见性规则', roles: ['sysadmin'], deliverable: 'admin-web-org' },
      { path: '/org/devices', title: '登录与终端管控', roles: ['sysadmin'], deliverable: 'admin-web-org' },
      { path: '/org/settings', title: '消息与文件设置', roles: ['sysadmin'], deliverable: 'admin-web-org' },
    ],
  },
  {
    title: '系统',
    items: [
      { path: '/oplog', title: '操作日志', roles: ['sysadmin'], deliverable: 'admin-web-oplog' },
      { path: '/ops/backup', title: '集群与备份', roles: ['sysadmin'], deliverable: 'admin-web-overview' },
    ],
  },
  {
    title: '开放平台',
    items: [
      { path: '/open/apps', title: '应用与机器人', roles: ['sysadmin'], deliverable: 'open-web-admin' },
      { path: '/open/sso', title: '统一认证', roles: ['sysadmin'], deliverable: 'open-web-admin' },
    ],
  },
  {
    title: 'AI 助手',
    items: [
      { path: '/ai/models', title: 'AI 模型与路由', roles: ['sysadmin'], deliverable: 'ai-web-admin' },
      { path: '/ai/usage', title: 'AI 用量与知识库', roles: ['sysadmin'], deliverable: 'ai-web-admin' },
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
