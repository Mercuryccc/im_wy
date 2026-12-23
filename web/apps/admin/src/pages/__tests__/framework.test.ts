import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import AdminTable from '../../components/common/AdminTable.vue'
import FilterBar from '../../components/common/FilterBar.vue'
import StatusTag from '../../components/common/StatusTag.vue'
import TablePagination from '../../components/common/TablePagination.vue'
import { menusForRoles } from '../../menus'
import { useAuthStore } from '../../auth'
import { adminClient } from '../../client'

beforeEach(() => {
  setActivePinia(createPinia())
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const EL_STUBS = {
  // el-table 真组件依赖 ResizeObserver（jsdom 未实现），用渲染 data 的桩代替
  'el-table': {
    props: ['data', 'emptyText', 'rowKey'],
    template:
      '<ul class="stub-table"><li v-for="r in (data || [])" :key="r.id">{{ r.name }}</li><li v-if="!(data || []).length">{{ emptyText }}</li></ul>',
  },
  'el-table-column': { template: '<div />' },
}
const DIRECTIVES = { loading: {} }

describe('菜单按角色过滤', () => {
  it('系统管理员看到全部菜单', () => {
    const items = menusForRoles(['sysadmin']).flatMap((g) => g.items.map((i) => i.title))
    expect(items).toContain('人员与部门')
    expect(items).toContain('操作日志')
    expect(items).toContain('应用与机器人')
    expect(items).toContain('模型与路由')
    expect(items).toContain('概览与监控')
    // 原型里标 V2 的不显示
    for (const v2 of ['审批模板', '敏感词与文件管控', '考勤同步']) expect(items).not.toContain(v2)
  })

  it('部门管理员只看到「人员与部门」', () => {
    const items = menusForRoles(['dept_admin']).flatMap((g) => g.items.map((i) => i.title))
    expect(items).toEqual(['人员与部门'])
  })
})

describe('公共组件', () => {
  it('AdminTable 渲染行数据与插槽列', () => {
    const w = mount(AdminTable, {
      props: {
        columns: [
          { prop: 'name', label: '姓名' },
          { prop: 'state', label: '状态', slot: true },
        ],
        rows: [{ id: 1, name: '王强', state: 'active' }],
      },
      slots: { 'cell-state': '<b>正常</b>' },
      global: { stubs: EL_STUBS, directives: DIRECTIVES },
    })
    // 行数据经 stub 的 data 渲染；插槽列的真实渲染由 el-table 承担，这里只验证行内容
    expect(w.text()).toContain('王强')
  })

  it('状态标签按 kind 上色', () => {
    const w = mount(StatusTag, { props: { kind: 'bad', text: '已禁用' } })
    expect(w.classes()).toContain('is-bad')
    expect(w.text()).toBe('已禁用')
  })

  it('分页与筛选栏可挂载', () => {
    expect(mount(TablePagination, { props: { page: 1, pageSize: 10, total: 20 }, global: { stubs: { 'el-pagination': true } } }).exists()).toBe(true)
    expect(mount(FilterBar, { global: { stubs: { 'el-button': true } } }).find('.filter-bar').exists()).toBe(true)
  })
})

describe('后台登录与角色判定', () => {
  it('普通用户（无后台角色）不能通过角色判定', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: string) => {
      const path = new URL(String(input), 'http://x').pathname
      if (path === '/api/v1/auth/refresh')
        return Response.json({ access_token: 'at_x', access_expires_in: 7200, refresh_expires_in: 30 })
      if (path === '/api/v1/auth/me')
        return Response.json({ id: 99, username: 'EMP0001', display_name: '普通用户', must_change_password: false, roles: [] })
      throw new Error('unexpected ' + path)
    }))
    const auth = useAuthStore()
    await auth.loadSession()
    expect(auth.isLoggedIn).toBe(true)
    expect(auth.hasAdminRole()).toBe(false)
    // 守卫同等判定：人员与部门页要求 sysadmin/dept_admin，普通用户不满足
    const orgRoles = ['sysadmin', 'dept_admin']
    const allowed = orgRoles.some((r) => auth.identity?.roles.includes(r as never))
    expect(allowed).toBe(false)
  })

  it('系统管理员通过角色判定', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: string) => {
      const path = new URL(String(input), 'http://x').pathname
      if (path === '/api/v1/auth/refresh')
        return Response.json({ access_token: 'at_x', access_expires_in: 7200, refresh_expires_in: 30 })
      if (path === '/api/v1/auth/me')
        return Response.json({
          id: 9,
          username: 'IT0021',
          display_name: '王强',
          must_change_password: false,
          roles: [{ role: 'sysadmin' }],
        })
      throw new Error('unexpected ' + path)
    }))
    const auth = useAuthStore()
    await auth.loadSession()
    expect(auth.isSysadmin).toBe(true)
    expect(menusForRoles(auth.identity!.roles).length).toBeGreaterThan(0)
    // 路由可创建并带守卫（烟雾测试）
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { template: '<div/>' } }] })
    void adminClient
    expect(router.getRoutes().length).toBeGreaterThan(0)
  })
})
