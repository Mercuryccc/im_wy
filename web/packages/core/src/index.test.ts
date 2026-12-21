import { describe, expect, it } from 'vitest'
import { describeRuntime } from './index'

describe('@im/core 空壳', () => {
  it('能区分浏览器与桌面端运行模式', () => {
    expect(describeRuntime({ runtime: 'browser' })).toContain('browser')
    expect(describeRuntime({ runtime: 'tauri' })).toContain('tauri')
  })
})
