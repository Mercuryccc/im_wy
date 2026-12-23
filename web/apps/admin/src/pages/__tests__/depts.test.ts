import type { AdminDept } from '@im/protocol'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, ref } from 'vue'
import DeptTree from '../org/DeptTree.vue'
import { useDepts, type DeptStore } from '../org/useDepts'
import { DEPTS, byText, click, fill, open, pageText, reset } from './fake'
import { on } from './fake-client'

vi.mock('../../client', async () => ({ adminClient: (await import('./fake-client')).fakeClient }))

let store: DeptStore
const picked = ref(0)
const Page = defineComponent({
  setup() {
    store = useDepts()
    void store.load()
    return () => h(DeptTree, { store, modelValue: picked.value, 'onUpdate:modelValue': (id: number) => (picked.value = id) })
  },
})
const names = (): string[] => [...document.querySelectorAll('.dept')].map((e) => e.textContent!.trim())

describe('部门树', () => {
  beforeEach(() => {
    reset()
    picked.value = 1
    on('GET /admin/depts', () => ({ items: DEPTS }))
  })

  it('按上级和排序组成树，展开选中部门的上级，显示人数', async () => {
    await open(Page)
    expect(names()).toEqual(['本单位8', '综合办公室2', '信息技术部6'])
    await click('.dept', '信息技术部6')
    expect(picked.value).toBe(3)
    expect(names()).toEqual(['本单位8', '综合办公室2', '信息技术部6', '运维组1', '网络与安全组1'])
    byText('.dept', '信息技术部6').querySelector<HTMLElement>('.chev')!.click()
    await vi.waitFor(() => expect(names()).toHaveLength(3))
    expect(picked.value).toBe(3)
  })

  it('搜索时带出上级，找不到时说明', async () => {
    await open(Page)
    await fill('搜索部门', '网络')
    expect(names()).toEqual(['本单位8', '信息技术部6', '网络与安全组1'])
    await fill('搜索部门', '没有这个')
    expect(pageText()).toContain('没有找到部门')
  })

  it('路径不写最上级；不认识的部门给出编号', async () => {
    await open(Page)
    expect([store.path(33), store.path(3), store.path(1), store.path(99)]).toEqual(['信息技术部 / 网络与安全组', '信息技术部', '本单位', '部门 99'])
  })

  it('部门管理员：上级只显示名称、不能点，管理范围从所管部门开始', async () => {
    const seen: AdminDept[] = DEPTS.filter((d) => d.id !== 4).map((d) => (d.id === 1 ? { ...d, total_count: 0 } : d))
    on('GET /admin/depts', () => ({ items: seen }))
    picked.value = 3
    await open(Page, {}, 'dept_admin', [3])
    expect(names()).toEqual(['本单位', '信息技术部6', '运维组1', '网络与安全组1'])
    expect((byText('.dept', '本单位') as HTMLButtonElement).disabled).toBe(true)
    expect(store.tops.value.map((d) => d.id)).toEqual([3])
    expect(store.byId.value.get(32)?.managed).toBe(true)
    expect(store.path(99)).toBe('管理范围外的部门')
  })
})
