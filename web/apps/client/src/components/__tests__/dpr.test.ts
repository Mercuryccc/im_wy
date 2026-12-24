import { afterEach, expect, it, vi } from 'vitest'
import { nextTick, watch } from 'vue'

afterEach(() => vi.unstubAllGlobals())

it('把窗口拖到缩放不同的显示器，像素倍数跟着变，之后再变也能知道', async () => {
  const asked: string[] = []
  let fire: () => void = () => undefined
  vi.stubGlobal('devicePixelRatio', 1)
  vi.stubGlobal('matchMedia', (query: string) => {
    asked.push(query)
    return { addEventListener: (_: string, fn: () => void) => (fire = fn) }
  })
  vi.resetModules()
  const { dpr } = await import('../dpr')
  expect(dpr.value).toBe(1)

  const seen: number[] = []
  watch(dpr, (v) => seen.push(v))
  for (const next of [1.5, 2]) {
    vi.stubGlobal('devicePixelRatio', next)
    fire()
    await nextTick()
  }
  expect(seen).toEqual([1.5, 2])
  expect(asked).toEqual(['(resolution: 1dppx)', '(resolution: 1.5dppx)', '(resolution: 2dppx)'])
})
