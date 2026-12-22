import { describe, expect, inject, it } from 'vitest'
import { randomPassword } from './accounts'
import { ACCOUNTS, failure, Terminal, until } from './harness'

describe('登录', () => {
  it('密码错误：错误码、剩余次数正确，输错 5 次后锁定，锁定期间密码对也进不去', async () => {
    const t = await Terminal.browser()
    for (let left = 4; left > 0; left--) {
      expect(await failure(t.login('locked', 'Wrong-password-1'))).toMatchObject({
        name: 'ApiError',
        status: 401,
        code: 'wrong_password',
        details: { remaining_attempts: left },
      })
    }
    expect(await failure(t.login('locked', 'Wrong-password-1'))).toMatchObject({ code: 'account_locked' })
    const locked = await failure(t.login('locked'))
    expect(locked).toMatchObject({ status: 403, code: 'account_locked' })
    expect(Number(locked.details?.retry_after)).toBeGreaterThan(800)
    expect(t.client.state).toBe('anonymous')
    expect(t.client.user).toBeUndefined()
  })

  it('已停用的账号：密码对时才说明已停用', async () => {
    const t = await Terminal.browser()
    expect(await failure(t.login('left', 'Wrong-password-1'))).toMatchObject({ code: 'wrong_password' })
    expect(await failure(t.login('left'))).toMatchObject({ status: 403, code: 'account_disabled' })
  })

  it('首次登录必须先改密：改之前不建连接，改完连上，之后用新密码登录', async () => {
    const t = await Terminal.browser()
    expect(await t.login('fresh')).toBe('must-change-password')
    expect(t.client.state).toBe('must-change-password')
    expect(await failure(t.client.org.me())).toMatchObject({ code: 'password_change_required' })
    expect(await failure(t.client.changePassword(inject('password'), 'short'))).toMatchObject({ code: 'weak_password' })
    const next = randomPassword()
    await t.client.changePassword(inject('password'), next)
    await t.online()
    await t.close()

    const again = await Terminal.browser()
    expect(await failure(again.login('fresh'))).toMatchObject({ code: 'wrong_password' })
    expect(await again.login('fresh', next)).toBe('ok')
  })
})

describe('浏览器端：刷新令牌在 Cookie 里', () => {
  it('登录后连上；页面刷新后凭 Cookie 恢复登录，设备不变，Cookie 换新', async () => {
    const t = await Terminal.browser()
    expect(await t.login('jia')).toBe('ok')
    await t.online()
    expect(t.client.user).toEqual({ id: ACCOUNTS.jia.id, username: ACCOUNTS.jia.username, display_name: ACCOUNTS.jia.name })
    await until('取到角色', () => t.client.roles.length > 0)
    expect(t.client.roles).toEqual([expect.objectContaining({ role: 'sysadmin' })])

    const cookie = t.profile.cookies.get('im_rt')
    expect(cookie?.path).toBe('/api/v1/auth/refresh')
    expect(cookie?.attrs).toEqual(expect.arrayContaining(['httponly', 'secure', 'samesite=strict']))
    const device = t.profile.storage.get('im.device_id')
    expect(device).toMatch(/^dv_/)

    t.link.cut() // 关掉旧页面，不退出登录
    const page = await Terminal.browser(t.profile)
    expect(await page.loadSession()).toBe('ok')
    await page.online()
    expect(page.client.user?.id).toBe(ACCOUNTS.jia.id)
    expect(page.profile.storage.get('im.device_id')).toBe(device)
    expect(page.profile.cookies.get('im_rt')?.value === cookie?.value).toBe(false)
  })

  it('旧的刷新令牌再次出现：拒绝，并让正在用的页面退回登录页', async () => {
    const t = await Terminal.browser()
    await t.login('yi')
    await t.online()
    const stolen = t.profile.copy()
    const page = await Terminal.browser(t.profile)
    t.link.cut()
    expect(await page.loadSession()).toBe('ok') // 换发了新令牌，stolen 里的作废
    await page.online()

    const thief = await Terminal.browser(stolen)
    expect(await thief.loadSession()).toBe('anonymous')
    await until('会话失效', () => page.expired > 0)
    expect(page.client.state).toBe('anonymous')
  })

  it('退出登录：Cookie 清掉，再打开页面要重新登录，留着的旧令牌也不能用', async () => {
    const t = await Terminal.browser()
    await t.login('yi')
    await t.online()
    const old = t.profile.copy()
    await t.client.logout()
    expect(t.client.state).toBe('anonymous')
    expect(t.profile.cookies.has('im_rt')).toBe(false)
    expect(await (await Terminal.browser(t.profile)).loadSession()).toBe('anonymous')
    expect(await (await Terminal.browser(old)).loadSession()).toBe('anonymous')
  })

  it('同一账号在另一个浏览器登录：前一个收到下线原因，退回登录页，不再重连', async () => {
    const first = await Terminal.browser()
    await first.login('yi')
    await first.online()
    const second = await Terminal.browser()
    await second.login('yi')
    await second.online()
    await until('被挤下线', () => first.kicked.length > 0)
    expect(first.kicked).toEqual([expect.objectContaining({ code: 'same_platform_login' })])
    expect(first.kicked[0]?.msg).not.toBe('')
    expect(first.client.state).toBe('anonymous')
  })
})

describe('桌面端：刷新令牌在响应体里', () => {
  it('重启程序后恢复登录；和浏览器端同时在线；退出后不能再恢复', async () => {
    const web = await Terminal.browser()
    await web.login('bing')
    await web.online()
    const app = await Terminal.desktop()
    await app.login('bing')
    await app.online()
    expect(app.profile.cookies.size).toBe(0)

    app.link.cut()
    const again = await Terminal.desktop(app.runtime.store)
    expect(await again.loadSession()).toBe('ok')
    await again.online()
    expect(web.client.state).toBe('online')
    expect(web.kicked).toEqual([])

    const saved = await app.runtime.store.get('im.refresh')
    await again.client.logout()
    expect(await app.runtime.store.get('im.refresh')).toBeUndefined()
    await app.runtime.store.set('im.refresh', saved)
    expect(await (await Terminal.desktop(app.runtime.store)).loadSession()).toBe('anonymous')
  })
})
