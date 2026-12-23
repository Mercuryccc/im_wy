/**
 * 从工作台打开应用（docs/api/http/workbench.md「免密打开的流程」）。
 *
 * 接入系统：换一次性登录码后立即打开对方首页。登录码只在 openSystem 的局部变量里经过，
 * 不放进响应式状态、不写日志，失败提示里也不带地址。
 * - 浏览器端：换码要等服务器，等回来再开新标签页会被浏览器拦截，所以点击时先开一个空白页，拿到地址再跳过去；
 * - 桌面端：交给系统默认浏览器。
 */
import { reactive } from 'vue'
import { ApiError } from '@im/core'
import { WorkbenchBuiltinAI, WorkbenchBuiltinNotices, WorkbenchBuiltinSpaces, type WorkbenchApp } from '@im/protocol'
import { im } from '../client'
import { isDesktop } from '../desktop/bridge'
import { openExternal } from '../desktop/external'
import { go as goFiles } from '../files/state'
import { toast, type ToastKind } from '../im/notify'
import { hasAiEntry, meId, openAiEntry } from '../im/session'
import { go as goNotices } from '../notices/route'
import { apps, loadApps } from './state'

/** 换登录码最多等这么久，免得空白页一直停着。 */
const CODE_TIMEOUT_MS = 10_000

/** 正在打开的接入系统（应用 ID）：打开期间再点不重复换码。 */
export const opening = reactive(new Set<number>())

interface Page {
  go(url: string): void | Promise<void>
  cancel(): void
  /** 等待期间用户自己把空白页关掉了。 */
  closed(): boolean
}

function blankPage(name: string): Page | undefined {
  const w = window.open('', '_blank')
  if (!w) return undefined
  // 对方页面不能反过来操作聊天页
  w.opener = null
  w.document.title = name
  w.document.body.textContent = `正在打开「${name}」…`
  return { go: (url) => w.location.replace(url), cancel: () => w.close(), closed: () => w.closed }
}

const externalPage: Page = { go: openExternal, cancel: () => undefined, closed: () => false }

function isWebUrl(url: string | undefined): url is string {
  return !!url && /^https?:\/\//i.test(url)
}

/** 失败提示多留一会儿：新标签页刚关掉，人要先回到这一页。 */
const fail = (text: string, kind: ToastKind = 'bad'): void => toast(text, kind, 6000)

export async function openSystem(app: WorkbenchApp): Promise<void> {
  const id = app.app_id
  if (!id || opening.has(id)) return
  const page = isDesktop() ? externalPage : blankPage(app.name)
  if (!page) return fail('浏览器拦截了新标签页，请允许本站打开新标签页，再点一次', 'warn')

  const who = meId.value
  opening.add(id)
  try {
    const target = apps.value.data.passwordless_enabled ? await passwordless(id, app) : { url: app.home_url, password: true }
    if (page.closed()) return
    // 等待期间退出了登录或换了账号：不替上一个人打开
    if (who !== meId.value) return page.cancel()
    if ('error' in target) {
      page.cancel()
      return fail(target.error)
    }
    if (!isWebUrl(target.url)) {
      page.cancel()
      return fail(`「${app.name}」登记的地址不正确，请联系管理员`)
    }
    try {
      await page.go(target.url)
    } catch {
      return fail('没能打开系统的默认浏览器，请再试一次')
    }
    if (target.password) toast('从工作台免密打开已关闭，请在打开的页面输入工号和密码', 'info', 6000)
  } finally {
    opening.delete(id)
  }
}

type Target = { url: string | undefined; password: boolean } | { error: string }

/** 换登录码，得到要打开的地址；开关刚被关掉时改为直接打开首页。 */
async function passwordless(id: number, app: WorkbenchApp): Promise<Target> {
  const abort = new AbortController()
  const timer = setTimeout(() => abort.abort(), CODE_TIMEOUT_MS)
  const begin = Date.now()
  try {
    const res = await im.workbench.loginCode(id, abort.signal)
    // 等待期间电脑睡眠过：登录码已经过期，打开也进不去
    if (Date.now() - begin >= res.expires_in * 1000) return { error: `打开「${app.name}」用的登录码已过期，请再点一次` }
    return { url: res.open_url, password: false }
  } catch (e) {
    const code = e instanceof ApiError ? e.code : ''
    if (code === 'feature_disabled') {
      void loadApps()
      return { url: app.home_url, password: true }
    }
    if (code === 'not_found') {
      void loadApps()
      return { error: '无法打开这个系统' }
    }
    if (code === 'rate_limited') return { error: '打开得太频繁了，请过一分钟再试' }
    return { error: `没能打开「${app.name}」：登录码没有换到，请检查网络后再点一次` }
  } finally {
    clearTimeout(timer)
  }
}

/** 打开自带功能。AI 助手页还没有，先打开最近的一个 AI 对话。 */
export function openBuiltin(key: string | undefined): void {
  if (key === WorkbenchBuiltinNotices) goNotices({ at: 'list', tab: 'all' })
  else if (key === WorkbenchBuiltinSpaces) goFiles({ at: 'home' })
  else if (key === WorkbenchBuiltinAI) {
    if (hasAiEntry.value) openAiEntry()
    else toast('还没有 AI 对话')
  }
}
