/** 哪些账号操作对这个人不能做、为什么；规则同 docs/api/http/admin.md，最后由服务端判断。 */
import type { AdminUser } from '@im/protocol'
import { useAuthStore } from '../../auth'
import type { DeptStore } from './useDepts'

/** finish：禁用时没做完的转交群、收回共享接着做。 */
export type UserAction = 'disable' | 'enable' | 'finish' | 'reset' | 'unlock' | 'roles' | 'move'
export type Blocked = (action: UserAction, u: AdminUser) => string | undefined

export function useLimits(store: DeptStore): Blocked {
  const auth = useAuthStore()
  const managed = (deptId: number): boolean => store.byId.value.get(deptId)?.managed ?? false
  return (action, u) => {
    if (u.builtin) return '系统内置账号'
    if (!auth.isSysadmin) {
      if (action === 'unlock' || action === 'roles') return '只有系统管理员能做'
      if (u.roles.some((r) => r.role === 'sysadmin')) return '系统管理员'
      if (!managed(u.depts.find((d) => d.primary)?.dept_id ?? 0)) return '主部门不在你的管理范围内'
      if (action === 'reset' && !adminDepts(u).every(managed)) return '还管理你管理范围外的部门，要由系统管理员重置'
    }
    // 重置自己的密码会让自己立即下线，来不及看新密码
    if (u.id === auth.identity?.id && (action === 'disable' || action === 'reset')) return '自己'
    if (u.state === 'disabled' && (action === 'disable' || action === 'reset' || action === 'roles')) return '账号已禁用'
    return undefined
  }
}

/** 此人是哪些部门的部门管理员；离开部门时，这个部门的角色随之撤销。 */
export const adminDepts = (u: AdminUser): number[] => u.roles.flatMap((r) => (r.dept ? [r.dept.id] : []))

/**
 * 这些人不再管理这些部门以后，哪些部门一个部门管理员都不剩：部门群跟着没有群管理员，先提醒。都有人管时返回空串。
 * 管理范围外的部门看不到还有谁在管，不提。
 */
export function unmanagedNote(store: DeptStore, leaving: AdminUser[], deptIds: number[]): string {
  const left = [...new Set(deptIds)].filter((id) => {
    const dept = store.byId.value.get(id)
    return dept?.managed && dept.admins.every((a) => leaving.some((u) => u.id === a.id))
  })
  return left.length ? noAdminNote(`“${left.map(store.path).join('”“')}”`) : ''
}
export const noAdminNote = (dept: string): string => `${dept}的部门群将没有群管理员；如果开着全员禁言，要重新任命部门管理员才能关闭。`

/** 禁用、重置密码会让终端全部下线。下线以后也能清除本地数据，但终端手里的登录已经作废，可能要等有人在上面登录才执行：动手前先提醒。只有系统管理员能清除。 */
export const wipeFirst = (sysadmin: boolean, next: '禁用' | '重置'): string =>
  `电脑或手机丢失、要收回设备的，请先${sysadmin ? '到“登录与终端管控”' : '联系系统管理员'}清除本地数据，再${next}。先${next}了也还能清除，但终端已经下线，可能要等有人在上面登录才会执行。`

export const labelOf = (u: AdminUser): string => `${u.display_name}（${u.username}）`
/** 张伟；张伟、李娜；张伟、李娜、王强等 5 人。 */
export function namesOf(list: AdminUser[]): string {
  const names = list.slice(0, 3).map((u) => u.display_name).join('、')
  return list.length > 3 ? `${names}等 ${list.length} 人` : names
}
