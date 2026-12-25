/**
 * 初始密码、应用凭证只给一次：请求还没返回，或密码还没确认保存时，离开页面前先问；关闭、刷新标签页用浏览器自带的提醒。
 * 登录已经失效的不问，直接去登录页：人员资料和密码不能留在屏幕上，密码可以再重置一次，凭证可以再换一次。
 */
import { onBeforeUnmount, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { useAuthStore } from '../../auth'
import { confirmDanger } from '../../components/common'

/** 现在在浏览器历史里的位置，由路由记在 history.state 里。 */
const position = (): number | undefined => (history.state as { position?: number } | null)?.position

/** 恢复一步地址要留的时间，毫秒。 */
const STEP = 100

/** unsaved 返回 true 时要问。在页面组件的 setup 里调用；不是初始密码的，传 what（没有保存的是什么）和 again（离开以后怎么办）。 */
export function guardPasswords(unsaved: () => boolean, what = '初始密码', again = '要再重置一次密码才行'): void {
  const auth = useAuthStore()
  const here = position()
  /** 正在问的这一次，和拦下了几次换页。遮罩拦不住浏览器后退：问的时候又后退，都等同一个框的回答。 */
  let asking: { answer: Promise<boolean>; times: number } | undefined

  onBeforeRouteLeave(async () => {
    if (!unsaved() || !auth.isLoggedIn) return true
    asking ??= { answer: confirmDanger(`${what}还没有保存，离开这个页面？`, { title: '离开页面', detail: `离开后无法再看到，${again}。`, confirmText: '离开', leaving: true }), times: 0 }
    const all = asking
    const nth = all.times++
    const yes = await all.answer
    asking = undefined
    if (yes || !auth.isLoggedIn) return true
    // 留下时每拦下一次，路由就把地址恢复一步；同时恢复几步它只认第一步，所以错开
    if (nth) await new Promise((r) => setTimeout(r, nth * STEP))
    if (nth === all.times - 1) setTimeout(stay, STEP)
    return false
  })
  /** 退回到历史里更早的同一个页面时，路由不算换页，那一步没有恢复：按位置补上，免得地址和页面对不上。 */
  function stay(): void {
    const now = position()
    if (here !== undefined && now !== undefined && now !== here) history.go(here - now)
  }

  const warn = (e: BeforeUnloadEvent): void => e.preventDefault()
  const off = (): void => window.removeEventListener('beforeunload', warn)
  watch(unsaved, (on) => (on ? window.addEventListener('beforeunload', warn) : off()))
  onBeforeUnmount(off)
}
