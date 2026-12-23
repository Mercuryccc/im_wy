import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('../../client', () => ({ im: { onUpgradeRequired: () => () => {} } }))

const { mayReload, onUpgradeRequired, upgradeInfo } = await import('../upgrade')

const MIN = 60_000

beforeEach(() => sessionStorage.removeItem('im.upgrade_reload'))
afterEach(() => vi.unstubAllGlobals())

describe('版本过低时自动刷新', () => {
  it('5 分钟内最多自动刷新一次', () => {
    const t = Date.now()
    expect(mayReload(t)).toBe(true)
    expect(mayReload(t + 1000)).toBe(false)
    expect(mayReload(t + 5 * MIN - 1)).toBe(false)
    expect(mayReload(t + 5 * MIN)).toBe(true)
  })

  it('本机时间被往回调过：不会一直不刷新', () => {
    const t = Date.now()
    expect(mayReload(t)).toBe(true)
    expect(mayReload(t - 60 * MIN)).toBe(true)
  })

  it('浏览器不让存：记不下时间就不自动刷新，免得反复刷新', () => {
    vi.stubGlobal('sessionStorage', {
      getItem: () => null,
      setItem: () => {
        throw new Error('QuotaExceededError')
      },
    })
    expect(mayReload()).toBe(false)
  })

  it('第一次刷新页面，刷新后仍然过低就只提示', () => {
    const reload = vi.fn()
    onUpgradeRequired({ min_version: '1.0.2' }, reload)
    onUpgradeRequired({ min_version: '1.0.2' }, reload)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(upgradeInfo.value).toEqual({ min_version: '1.0.2' })
  })

  it('桌面端刷新页面换不了版本：不刷新，只提示', () => {
    vi.stubGlobal('window', Object.assign(Object.create(globalThis.window ?? null), { __TAURI_INTERNALS__: {} }))
    const reload = vi.fn()
    onUpgradeRequired({ latest_version: '1.0.4' }, reload)
    expect(reload).not.toHaveBeenCalled()
    expect(upgradeInfo.value).toEqual({ latest_version: '1.0.4' })
  })
})
