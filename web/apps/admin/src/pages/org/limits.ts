/** 哪些账号操作对这个人不能做、为什么；规则同 docs/api/http/admin.md，最后由服务端判断。 */
import type { AdminUser } from '@im/protocol'
import { useAuthStore } from '../../auth'
import type { DeptStore } from './useDepts'

/** finish：禁用时没做完的转交群、收回共享接着做。 */
export type UserAction = 'disable' | 'enable' | 'finish' | 'reset' | 'unlock' | 'roles' | 'move'
export type Blocked = (action: UserAction, u: AdminUser) => string | undefined

export function useLimits(store: DeptStore): Blocked {
  const auth = useAuthStore()
  return (action, u) => {
    if (u.builtin) return '系统内置账号'
    if (!auth.isSysadmin) {
      if (action === 'unlock' || action === 'roles') return '只有系统管理员能做'
      if (u.roles.some((r) => r.role === 'sysadmin')) return '系统管理员'
      if (!store.byId.value.get(u.depts.find((d) => d.primary)?.dept_id ?? 0)?.managed) return '主部门不在你的管理范围内'
    }
    // 重置自己的密码会让自己立即下线，来不及看新密码
    if (u.id === auth.identity?.id && (action === 'disable' || action === 'reset')) return '自己'
    if (u.state === 'disabled' && (action === 'disable' || action === 'reset' || action === 'roles')) return '账号已禁用'
    return undefined
  }
}

export const labelOf = (u: AdminUser): string => `${u.display_name}（${u.username}）`
/** 张伟；张伟、李娜；张伟、李娜、王强等 5 人。 */
export function namesOf(list: AdminUser[]): string {
  const names = list.slice(0, 3).map((u) => u.display_name).join('、')
  return list.length > 3 ? `${names}等 ${list.length} 人` : names
}
