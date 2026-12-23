import { describe, expect, it } from 'vitest'
import { ref } from 'vue'
import type { RowVM } from '../rows'
import { useSelection } from '../select'

const row = (key: string, forward = 'any') => ({ kind: 'message', key, forward }) as RowVM

describe('多选消息', () => {
  it('从一条开始，点一下选中、再点取消；按显示顺序排，和点的先后无关', () => {
    const s = useSelection(() => [row('a'), row('b'), row('c', 'merged')])
    expect(s.active.value).toBe(false)
    s.start('b')
    s.toggle('c')
    s.toggle('a')
    expect(s.picked.value.map((r) => r.key)).toEqual(['a', 'b', 'c'])
    expect(s.mergedOnly.value).toBe(1)
    s.toggle('c')
    expect(s.mergedOnly.value).toBe(0)
    s.stop()
    expect([s.active.value, s.picked.value.length]).toEqual([false, 0])
  })

  it('最多 100 条：第 101 条选不上；取消一条后又能选', () => {
    const rows = Array.from({ length: 101 }, (_, i) => row(`m${i}`))
    const s = useSelection(() => rows)
    s.start('m0')
    for (let i = 1; i < 100; i++) expect(s.toggle(`m${i}`)).toBe(true)
    expect(s.toggle('m100')).toBe(false)
    expect(s.picked.value).toHaveLength(100)
    s.toggle('m0')
    expect(s.toggle('m100')).toBe(true)
  })

  it('系统消息、发送中的选不上；选好之后被撤回的自动去掉，也不占名额', () => {
    const rows = ref<RowVM[]>([row('a'), row('b'), row('x', 'none'), { kind: 'system', key: 's', text: '', canReedit: false, originalText: '' }])
    const s = useSelection(() => rows.value)
    s.start('a')
    for (const k of ['b', 'x', 's']) s.toggle(k)
    expect(s.picked.value.map((r) => r.key)).toEqual(['a', 'b'])
    rows.value = [{ kind: 'system', key: 'a', text: '你撤回了一条消息', canReedit: false, originalText: '' }, row('b')]
    expect(s.picked.value.map((r) => r.key)).toEqual(['b'])
  })
})
