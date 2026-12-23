/**
 * 后台登录与角色（后台框架与公共组件交付项）。
 *
 * 角色来自 GET /api/v1/auth/me 的 roles：sysadmin（系统管理员）、
 * dept_admin（部门管理员，带所管部门）；只有这两种，没有审计员
 * （协议注释明确，V1 不设审计员、不做消息审计）。
 */
import { defineStore } from 'pinia'
import { adminClient } from './client'

export type AdminRole = 'sysadmin' | 'dept_admin'

export interface AdminIdentity {
  id: number
  username: string
  display_name: string
  roles: AdminRole[]
  /** 部门管理员所管的部门（me 返回时才有）。 */
  deptId?: number
}

interface AuthMeRole {
  role: string
  dept_id?: number
}

export const useAuthStore = defineStore('auth', {
  state: () => ({
    identity: undefined as AdminIdentity | undefined,
    loaded: false,
    /** 被动退出的原因，登录页显示一次。 */
    notice: '',
  }),
  getters: {
    isLoggedIn: (s) => s.loaded && s.identity !== undefined,
    isSysadmin: (s) => s.identity?.roles.includes('sysadmin') ?? false,
    isDeptAdmin: (s) => s.identity?.roles.includes('dept_admin') ?? false,
  },
  actions: {
    /** 页面加载/刷新后调用：凭 Cookie 恢复会话并取角色。 */
    async loadSession(): Promise<void> {
      try {
        await adminClient.loadSession()
        await this.fetchMe()
      } catch {
        this.identity = undefined
      } finally {
        this.loaded = true
      }
    },
    async fetchMe(): Promise<void> {
      const me = await adminClient.api.me()
      const roles = (me.roles ?? []) as unknown as Array<AuthMeRole | string>
      const norm = roles.map((r) => (typeof r === 'string' ? { role: r } : r))
      this.identity = {
        id: me.id,
        username: me.username,
        display_name: me.display_name,
        roles: norm.map((r) => r.role).filter((r): r is AdminRole => r === 'sysadmin' || r === 'dept_admin'),
        deptId: norm.find((r) => r.role === 'dept_admin')?.dept_id,
      }
    },
    async login(username: string, password: string): Promise<'ok' | 'must-change-password'> {
      const outcome = await adminClient.login(username, password)
      this.notice = ''
      if (outcome === 'ok') {
        await this.fetchMe()
        this.loaded = true
      }
      return outcome
    },
    /** 本机立即退出；服务端的吊销由连接层在后台做，连不上时稍后补，不用等。 */
    async logout(): Promise<void> {
      this.notice = ''
      this.identity = undefined // 先清掉：连接层随后变成未登录，session.ts 据此区分是不是本人退出的
      void adminClient.logout()
    },
    /** 无后台权限（两个角色都没有）：普通用户不能进后台。 */
    hasAdminRole(): boolean {
      return this.identity !== undefined && this.identity.roles.length > 0
    },
  },
})
