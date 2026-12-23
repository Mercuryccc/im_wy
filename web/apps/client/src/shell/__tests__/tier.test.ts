import { afterEach, describe, expect, it, vi } from 'vitest'
import { tier, tierOf } from '../tier'

afterEach(() => {
  vi.unstubAllGlobals()
  window.dispatchEvent(new Event('resize'))
})

describe('窗口档位', () => {
  it('按逻辑宽度分档：1440、2400 是分界', () => {
    expect([1280, 1439].map(tierOf)).toEqual(['narrow', 'narrow'])
    expect([1440, 1920, 2399].map(tierOf)).toEqual(['base', 'base', 'base'])
    // 2560 是 2K 屏，也是 4K 屏按 150% 缩放后的宽度
    expect([2400, 2560, 3840].map(tierOf)).toEqual(['wide', 'wide', 'wide'])
  })

  it('窗口大小变了跟着变', () => {
    vi.stubGlobal('innerWidth', 2560)
    window.dispatchEvent(new Event('resize'))
    expect(tier.value).toBe('wide')
    vi.stubGlobal('innerWidth', 1280)
    window.dispatchEvent(new Event('resize'))
    expect(tier.value).toBe('narrow')
  })
})
