/**
 * 部门树的数据：GET /admin/depts 平铺返回，这里组成树、算路径和管理范围。
 * 部门管理员还会拿到所管部门的各级上级（只有名称，计数为 0），用来显示层级，不能点。
 */
import type { AdminDept } from '@im/protocol'
import { computed, ref, type ComputedRef, type Ref } from 'vue'
import { useAuthStore } from '../../auth'
import { listDepts } from '../../api/org'

export interface DeptNode extends AdminDept {
  level: number
  children: DeptNode[]
  /** 在当前管理员的管理范围内（系统管理员是全部）。 */
  managed: boolean
}

export interface DeptStore {
  tree: ComputedRef<DeptNode[]>
  byId: ComputedRef<Map<number, DeptNode>>
  loading: Ref<boolean>
  error: Ref<unknown>
  load: () => Promise<void>
  path: (id: number) => string
  /** 管理范围最上面的部门：系统管理员是“本单位”，部门管理员是所管的部门。 */
  tops: ComputedRef<DeptNode[]>
}

export function useDepts(): DeptStore {
  const auth = useAuthStore()
  const items = ref<AdminDept[]>([])
  const loading = ref(false)
  const error = ref<unknown>()

  const byId = computed(() => {
    const own = new Set(auth.identity?.deptIds ?? [])
    const nodes = new Map<number, DeptNode>(items.value.map((d) => [d.id, { ...d, level: 0, children: [], managed: false }]))
    const roots: DeptNode[] = []
    for (const n of nodes.values()) {
      const parent = n.parent_id ? nodes.get(n.parent_id) : undefined
      if (parent) parent.children.push(n)
      else roots.push(n)
    }
    const walk = (n: DeptNode, level: number, managed: boolean): void => {
      n.level = level
      n.managed = managed || own.has(n.id)
      n.children.sort((a, b) => a.sort - b.sort || a.id - b.id)
      for (const c of n.children) walk(c, level + 1, n.managed)
    }
    for (const r of roots) walk(r, 0, auth.isSysadmin)
    return nodes
  })
  const parentOf = (n: DeptNode): DeptNode | undefined => (n.parent_id ? byId.value.get(n.parent_id) : undefined)
  const tree = computed(() => [...byId.value.values()].filter((n) => !parentOf(n)))
  const tops = computed(() => [...byId.value.values()].filter((n) => n.managed && !parentOf(n)?.managed))

  async function load(): Promise<void> {
    loading.value = true
    try {
      items.value = await listDepts()
      error.value = undefined
    } catch (e) {
      error.value = e
    } finally {
      loading.value = false
    }
  }

  /** 信息技术部 / 网络与安全组；最上级的“本单位”不写。 */
  function path(id: number): string {
    const names: string[] = []
    for (let n = byId.value.get(id); n; n = parentOf(n)) if (parentOf(n) || names.length === 0) names.unshift(n.name)
    return names.length ? names.join(' / ') : `部门 ${id}`
  }

  return { tree, byId, loading, error, load, path, tops }
}
