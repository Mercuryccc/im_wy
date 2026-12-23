import { describe, expect, it, vi } from 'vitest'
import { ApiError, type ImClient } from '@im/core'
import { ssoEntryOf, useSso } from '../sso'

const APP = { id: 5, name: '单点登录测试系统' }
const err = (status: number, code: string, msg = '') => async () => Promise.reject(new ApiError(status, code, msg))

function setup(over: { request?: () => Promise<unknown>; login?: () => Promise<unknown> } = {}, entry: object = { reqId: 'sr_1' }) {
  const request = vi.fn(over.request ?? (async () => ({ status: 'login_required', app: APP, protocol: 'oidc' })))
  const login = vi.fn(over.login ?? (async () => ({ redirect_url: 'https://sso-test.unit.local/oidc/callback?code=c' })))
  const go = vi.fn()
  const sso = useSso({ sso: { request, login } } as unknown as Pick<ImClient, 'sso'>, entry, go)
  return { sso, request, login, go }
}

describe('统一登录页', () => {
  it('只认 /login 上的 sso_req 和 sso_error，两个都有时按错误显示', () => {
    const at = (pathname: string, search: string) => ssoEntryOf({ pathname, search })
    expect(at('/login', '?sso_req=sr_1')).toEqual({ reqId: 'sr_1' })
    expect(at('/login/', '?sso_error=invalid_client&sso_req=sr_1')).toEqual({ error: 'invalid_client' })
    for (const [path, q] of [['/login', ''], ['/login', '?sso_req='], ['/', '?sso_req=sr_1'], ['/login', '?sso=x']] as const) expect(at(path, q)).toBeUndefined()
  })

  it('要登录：给出系统名称和预填的工号；登录后跳回接入系统', async () => {
    const { sso, request, login, go } = setup({ request: async () => ({ status: 'login_required', app: APP, protocol: 'oidc', login_hint: 'IT0002' }) })
    await sso.load()
    expect(request).toHaveBeenCalledWith('sr_1')
    expect([sso.app.value?.name, sso.hint.value, sso.problem.value]).toEqual([APP.name, 'IT0002', undefined])
    expect(await sso.login('IT0002', 'x')).toBe(true)
    expect(login).toHaveBeenCalledWith('sr_1', 'IT0002', 'x')
    expect(go).toHaveBeenCalledWith('https://sso-test.unit.local/oidc/callback?code=c')
  })

  it('当前会话的账号不在范围：无权访问，写明是谁', async () => {
    const { sso } = setup({ request: async () => ({ status: 'access_denied', app: APP, protocol: 'oidc', user: { id: 21, display_name: '李娜' } }) })
    await sso.load()
    expect(sso.problem.value).toEqual({ title: '无权访问', text: '你（李娜）不在单点登录测试系统的可登录范围内，请联系信息技术部门开通。' })
  })

  it('地址里带错误码：不请求接口，不认识的错误码也有说明', async () => {
    const texts: string[] = []
    for (const error of ['invalid_client', 'invalid_redirect_uri', 'app_unavailable', 'new_code']) {
      const { sso, request } = setup({}, { error })
      await sso.load()
      expect(request).not.toHaveBeenCalled()
      expect(sso.problem.value?.title).toBe('无法登录')
      texts.push(sso.problem.value!.text)
    }
    const odd = setup({}, { error: 'constructor' }).sso
    await odd.load()
    expect(odd.problem.value?.text).toBe(texts[3])
    expect(new Set(texts).size).toBe(4)
    expect(texts[2]).toContain('已停用单点登录')
  })

  it('读取失败能重试，过期的不能', async () => {
    let down = true
    const { sso } = setup({ request: async () => (down ? Promise.reject(new TypeError('failed')) : { status: 'login_required', app: APP, protocol: 'cas' }) })
    await sso.load()
    expect(sso.problem.value?.retry).toBe(true)
    down = false
    await sso.load()
    expect([sso.problem.value, sso.app.value?.name]).toEqual([undefined, APP.name])
    const gone = setup({ request: err(404, 'sso_request_not_found') }).sso
    await gone.load()
    expect(gone.problem.value).toEqual({ title: '无法登录', text: '登录请求已过期，请回到原系统重新登录。' })
  })

  it('登录时才发现过期、停用、不在范围：改成整页说明；密码不对照抛给表单', async () => {
    for (const [code, title] of [['sso_request_not_found', '无法登录'], ['sso_app_unavailable', '无法登录'], ['sso_access_denied', '无权访问']] as const) {
      const { sso, go } = setup({ login: err(403, code, '你不在范围内') })
      await sso.load()
      expect(await sso.login('IT0002', 'x')).toBe(false)
      expect(sso.problem.value?.title).toBe(title)
      expect(go).not.toHaveBeenCalled()
    }
    const { sso } = setup({ login: err(401, 'wrong_password', '密码错误') })
    await sso.load()
    await expect(sso.login('IT0002', 'x')).rejects.toMatchObject({ code: 'wrong_password' })
    expect(sso.problem.value).toBeUndefined()
  })

  it('回跳地址不是网页：不跳', async () => {
    const { sso, go } = setup({ login: async () => ({ redirect_url: 'javascript:alert(1)' }) })
    expect(await sso.login('IT0002', 'x')).toBe(false)
    expect(sso.problem.value?.title).toBe('无法登录')
    expect(go).not.toHaveBeenCalled()
  })
})
