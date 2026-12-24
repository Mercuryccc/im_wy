/**
 * 后台的登录状态：会话失效时清掉身份、回登录页（业务页面随路由卸载，人员资料不留在屏幕上）；
 * 每 5 分钟重新取一次角色（auth.md「管理后台重新取角色」）。
 */
import { ApiError } from '@im/core'
import type { Router } from 'vue-router'
import { useAuthStore } from './auth'
import { adminClient } from './client'
import { closeMessageBoxes } from './components/common/useConfirm'

const ROLES_EVERY_MS = 5 * 60_000
const EXPIRED = '登录已失效，请重新登录。'

/** 返回停止函数。 */
export function watchSession(router: Router): () => void {
  const auth = useAuthStore()

  function leave(notice: string): void {
    auth.identity = undefined
    // 没有后台权限的账号就停在登录页：那里已经有说明，不留给下一个登录的人
    if (router.currentRoute.value.path !== '/login') auth.notice = notice
    void router.replace('/login')
  }

  async function refreshRoles(): Promise<void> {
    const id = auth.identity?.id
    if (id === undefined) return
    try {
      await auth.fetchMe().catch(async (e: unknown) => {
        if (!(e instanceof ApiError && e.code === 'unauthorized')) throw e
        // 令牌被吊销：rest 的请求会先刷新令牌，刷新被拒就退出登录
        await adminClient.rest.get('/auth/me')
        await auth.fetchMe()
      })
    } catch {
      return // 连不上时等下一次；登录失效的由下面的 onStateChange 处理
    }
    // 取的途中退出了：不能把身份又放回来
    if (adminClient.state === 'anonymous') auth.identity = undefined
    else if (auth.identity?.id !== id) leave(EXPIRED) // 同一浏览器的聊天页换了人登录
    else if (!auth.hasAdminRole()) leave('你的后台管理权限已取消，如有疑问请联系系统管理员。')
    else {
      const need = router.currentRoute.value.meta.roles as string[] | undefined
      if (need && !need.some((r) => auth.identity?.roles.includes(r as never))) void router.replace('/')
    }
  }

  const timer = setInterval(() => void refreshRoles(), ROLES_EVERY_MS)
  const offs = [
    // 确认框挂在 body 上，不随页面卸载：带着人名盖住登录页
    router.afterEach((to) => to.path === '/login' && closeMessageBoxes()),
    // 会话被吊销、别的标签页退出登录；本人在后台点“退出登录”时身份已经先清掉
    adminClient.onStateChange((state) => {
      if (state === 'anonymous' && auth.identity) leave(EXPIRED)
    }),
    adminClient.onWiped((msg) => (auth.notice = msg)),
  ]
  return () => {
    clearInterval(timer)
    for (const off of offs) off()
  }
}
