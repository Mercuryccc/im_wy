import { describe, expect, it } from 'vitest'
import { createRuntime, describeRuntime, detectRuntime } from './index'

describe('@im/core 骨架', () => {
  it('能区分浏览器与桌面端运行模式', () => {
    expect(describeRuntime({ runtime: 'browser' })).toContain('browser')
    expect(describeRuntime({ runtime: 'tauri' })).toContain('tauri')
  })

  it('jsdom 下检测为浏览器端，统一入口给出可用的适配', async () => {
    expect(detectRuntime()).toBe('browser')
    const rt = createRuntime()
    expect(rt.kind).toBe('browser')
    await rt.store.set('k', 42)
    expect(await rt.store.get('k')).toBe(42)
    await expect(rt.transport.start()).resolves.toBeUndefined()
  })
})
