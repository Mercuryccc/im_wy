/**
 * 后台登录与角色（后台框架与公共组件交付项）。
 *
 * 角色来自 GET /api/v1/auth/me 的 roles：sysadmin（系统管理员）、
 * dept_admin（部门管理员，带所管部门）；只有这两种，没有审计员
 * （协议注释明确，V1 不设审计员、不做消息审计）。
 */
import { ApiError } from '@im/core'
import type { AuthMeResponse } from '@im/protocol'
import { defineStore } from 'pinia'
import { adminClient } from './client'

/** 后台没有改密页：在聊天页改。 */
export const MUST_CHANGE = '首次登录需要修改密码：请先在聊天客户端登录并修改密码，再回到后台。'

export const NO_ROLE = '你的账号没有后台管理权限，如有疑问请联系系统管理员。'
const UNREACHABLE = '暂时连不上服务器，请稍后刷新页面重试。'

export type AdminRole = 'sysadmin' | 'dept_admin'

export interface AdminIdentity {
  id: number
  username: string
  display_name: string
  roles: AdminRole[]
  /** 部门管理员所管的部门；一人可以管多个，管理范围还含它们的下级部门。 */
  deptIds: number[]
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
    /** 页面加载/刷新后调用：凭 Cookie 恢复会话并取角色。没问到服务器的不算没登录：说明原因，下次换页再取。 */
    async loadSession(): Promise<void> {
      this.identity = undefined
      let reached = true
      try {
        const outcome = await adminClient.loadSession()
        if (outcome === 'must-change-password') this.notice = MUST_CHANGE
        else if (outcome === 'unreachable') reached = false
        else if (outcome === 'ok') {
          await this.fetchMe()
          if (!this.hasAdminRole()) this.notice = NO_ROLE
        }
      } catch (e) {
        // 返回 401 而连接层还留着会话的，是换令牌时连不上
        reached = e instanceof ApiError && e.code === 'unauthorized' && adminClient.state === 'anonymous'
      }
      if (!reached) this.notice = UNREACHABLE
      this.loaded = reached
    },
    /** 经 rest 取：返回 401 时会换上新令牌再取（别的标签页可能刚换过）；刷新也被拒绝才算没登录。 */
    async fetchMe(): Promise<void> {
      const me = await adminClient.rest.get<AuthMeResponse>('/auth/me')
      const roles = me.roles ?? []
      this.identity = {
        id: me.id,
        username: me.username,
        display_name: me.display_name,
        roles: roles.map((r) => r.role).filter((r): r is AdminRole => r === 'sysadmin' || r === 'dept_admin'),
        deptIds: roles.flatMap((r) => (r.role === 'dept_admin' && r.dept ? [r.dept.id] : [])),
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
