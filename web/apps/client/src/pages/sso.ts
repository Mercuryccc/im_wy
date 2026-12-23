/**
 * 统一登录页的状态（docs/api/sso.md「统一登录页接口」）：接入系统把浏览器带到 /login?sso_req=…，或参数不对时带到 /login?sso_error=…。
 * 登录只交给统一认证接口，不登录聊天，也不影响这个浏览器里已经打开的聊天。
 */
import { ref } from 'vue'
import { ApiError, type ImClient } from '@im/core'
import type { SSOAppBrief } from '@im/protocol'

/** 页面地址带来的：登录请求 ID，或错误码。 */
export interface SsoEntry {
  reqId?: string
  error?: string
}

/** 表单不能用时整页显示的说明；retry：读取失败，可以再读一次。 */
export interface SsoProblem {
  title: string
  text: string
  retry?: boolean
}

const CANNOT = '无法登录'
const DENIED = '无权访问'
/** 地址里的错误码（sso_error）对应的说明。 */
const PAGE_ERRORS = new Map([
  ['invalid_client', '该系统没有在本系统登记，无法用本系统账号登录，请联系信息技术部门。'],
  ['invalid_redirect_uri', '该系统的登录地址没有登记，为了安全已停止登录，请联系信息技术部门。'],
  ['app_unavailable', '该系统已停用单点登录，请联系信息技术部门。'],
])
const UNKNOWN_ERROR = '该系统的登录请求有误，请联系信息技术部门。'
const EXPIRED = '登录请求已过期，请回到原系统重新登录。'

/** 从页面地址读；不是从接入系统跳来的返回 undefined。 */
export function ssoEntryOf(loc: Pick<Location, 'pathname' | 'search'>): SsoEntry | undefined {
  if (!/^\/login\/?$/.test(loc.pathname)) return undefined
  const q = new URLSearchParams(loc.search)
  const [error, reqId] = [q.get('sso_error'), q.get('sso_req')]
  if (error) return { error }
  return reqId ? { reqId } : undefined
}

export function useSso(client: Pick<ImClient, 'sso'>, entry: SsoEntry, go: (url: string) => void) {
  const loading = ref(false)
  const app = ref<SSOAppBrief>()
  const hint = ref<string>()
  const problem = ref<SsoProblem>()

  async function load(): Promise<void> {
    if (!entry.reqId) {
      problem.value = { title: CANNOT, text: PAGE_ERRORS.get(entry.error ?? '') ?? UNKNOWN_ERROR }
      return
    }
    if (loading.value) return
    loading.value = true
    problem.value = undefined
    try {
      const info = await client.sso.request(entry.reqId)
      app.value = info.app
      hint.value = info.login_hint
      if (info.status === 'access_denied') {
        const who = info.user ? `你（${info.user.display_name}）` : '你的账号'
        problem.value = { title: DENIED, text: `${who}不在${info.app.name}的可登录范围内，请联系信息技术部门开通。` }
      }
    } catch (e) {
      if (!block(e)) {
        const text = e instanceof ApiError ? e.msg : '无法连接服务器，请确认内网连接后重试'
        problem.value = { title: '登录请求没有读取成功', text, retry: true }
      }
    } finally {
      loading.value = false
    }
  }

  /** 再试也没用的错误改成整页说明；返回 false 的由表单显示。 */
  function block(e: unknown): boolean {
    if (!(e instanceof ApiError)) return false
    if (e.code === 'sso_request_not_found') problem.value = { title: CANNOT, text: EXPIRED }
    else if (e.code === 'sso_app_unavailable') problem.value = { title: CANNOT, text: PAGE_ERRORS.get('app_unavailable')! }
    else if (e.code === 'sso_access_denied') problem.value = { title: DENIED, text: e.msg }
    else return false
    return true
  }

  /** 登录并跳回接入系统；返回 false 表示已经改成整页说明，其余错误照抛给表单。 */
  async function login(username: string, password: string): Promise<boolean> {
    try {
      const { redirect_url } = await client.sso.login(entry.reqId ?? '', username, password)
      // 地址由服务端按登记的白名单给出；这里只再挡住不是网页的地址
      if (!/^https?:\/\//i.test(redirect_url)) {
        problem.value = { title: CANNOT, text: UNKNOWN_ERROR }
        return false
      }
      go(redirect_url)
      return true
    } catch (e) {
      if (block(e)) return false
      throw e
    }
  }

  return { loading, app, hint, problem, load, login }
}
