<script setup lang="ts">
/**
 * 在线终端（原型 AdminDevices 最上面的卡片）：强制下线、清除本地数据，都要先确认。
 * 状态里另有“已退出登录”的（原型没有）：登录已经失效，但退出登录不删本地数据，丢了的电脑要在这里找，只能清除。
 * 做完后在原来的行上写结果，不自动重新取：行的位置不会变，不容易点错下一个；每次取第一页也都会写操作日志。
 */
import { ApiError } from '@im/core'
import type { AdminDevice } from '@im/protocol'
import { computed, reactive, ref, watch } from 'vue'
import { kickDevice, listDevices, wipeDevice } from '../../api/devices'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminTable, StatusTag, TablePagination, confirmDanger, failResult, okResult, type ColumnDef } from '../../components/common'
import { shortTime } from '../../format'
import { useWide } from '../../useWide'
import { PLATFORMS, platformName } from './labels'
import PersonCell from './PersonCell.vue'

const iconOf = (platform: string): 'screen' | 'browser' | 'phone' => (platform === 'windows' ? 'screen' : platform === 'web' ? 'browser' : 'phone')
const wide = useWide()
const query = reactive({ q: '', platform: '', status: 'online' })
const rows = ref<AdminDevice[]>([])
const counts = reactive({ total: 0, devices: 0, users: 0 })
const page = ref(1)
const pageSize = computed(() => (wide.value ? 20 : 10))
const loading = ref(false)
const failed = ref(false)
/** 正在操作的终端；一次只做一个。 */
const busy = ref('')
/** 做过的操作按终端记，不写在行上：操作途中刷新会换掉整行。wipe 清除的进度；gone 终端已经不在，没有可做的了。 */
const done = ref(new Map<string, { wipe?: string; gone?: boolean }>())
const wipeOf = (d: AdminDevice): string | undefined => done.value.get(d.id)?.wipe ?? d.wipe

const all = computed(() => query.status === 'all')
const loggedOut = computed(() => query.status === 'logged_out')
const columns = computed<ColumnDef[]>(() => [
  { prop: 'user', label: '用户', width: 184, slot: true },
  { prop: 'platform', label: '终端', minWidth: 264, slot: true },
  { prop: 'ip', label: 'IP', width: wide.value ? 280 : 144, slot: true },
  { prop: 'client_version', label: '版本', width: 144, slot: true },
  { prop: 'logged_in_at', label: loggedOut.value ? '最近登录' : '登录时间', width: 136, slot: true },
  ...(all.value || loggedOut.value ? [{ prop: 'online', label: '状态', width: 208, slot: true }] : []),
  { prop: 'ops', label: '操作', width: 208, align: 'right' as const, fixed: 'right' as const, slot: true, tooltip: false },
])
const sub = computed(() => (failed.value ? '' : loggedOut.value ? '上面可能还有聊天记录和文件' : `${all.value ? '在线 ' : ''}${counts.devices} 个 · ${counts.users} 人`))

/** 浏览器 · Edge；Windows 客户端 · 电脑名。 */
const termOf = (d: AdminDevice): string => [platformName(d.platform), d.name].filter(Boolean).join(' · ')
/** 带上工号：同名的人只看姓名分不出来。 */
const whose = (d: AdminDevice): string => `${d.user.display_name}（${d.username}）的${/^\w/.test(termOf(d)) ? ' ' : ''}${termOf(d)}`

const filters = computed(() => ({ q: query.q.trim() || undefined, platform: query.platform || undefined, status: query.status }))
let latest = 0
async function load(): Promise<void> {
  const seq = ++latest
  const old = [...done.value.keys()] // 取列表途中才做完的，取回来的可能还是之前的样子，要留着
  loading.value = true
  try {
    const res = await listDevices({ ...filters.value, page: page.value, page_size: pageSize.value })
    if (seq !== latest) return // 已经换了条件，旧的结果不要
    failed.value = false
    rows.value = res.items
    for (const id of old) done.value.delete(id)
    Object.assign(counts, { total: res.total, devices: res.online_devices, users: res.online_users })
    // 最后一页的终端都下线了：退回还有内容的那一页
    const last = Math.max(1, Math.ceil(res.total / pageSize.value))
    if (page.value > last) {
      page.value = last
      await load()
    }
  } catch (e) {
    if (seq !== latest) return
    failed.value = true
    rows.value = []
    failResult(e)
  } finally {
    if (seq === latest) loading.value = false
  }
}
watch([filters, pageSize], () => {
  page.value = 1
  void load()
}, { immediate: true })

async function run(d: AdminDevice, work: () => Promise<void>, gone: boolean): Promise<void> {
  busy.value = d.id
  try {
    await work()
  } catch (e) {
    // 刚退出登录、被别人下线，或者终端已经不存在
    if (e instanceof ApiError && e.status === 404) done.value.set(d.id, { gone })
    failResult(e)
  } finally {
    busy.value = ''
  }
}

async function kick(d: AdminDevice): Promise<void> {
  const what = d.online ? `让${whose(d)}（${d.ip || 'IP 未知'}）立即下线？` : `移除${whose(d)}的登录？`
  const web = d.platform === 'web'
  const detail = [
    `${d.online ? '' : '这个终端现在不在线。'}要重新输入密码才能再用；${web ? '' : '终端上的聊天记录不会删除。'}此人的统一认证登录同时作废，其他内网系统有的也会退出。该操作会写入操作日志。`,
    web ? '' : '电脑或手机丢失时请改用“清除本地数据”，它会同时让终端下线。先下线了也还能清除（状态选“已退出登录，电脑上可能还有数据”），但可能要等有人在上面登录才会执行。',
  ]
  if (!(await confirmDanger(what, { title: '强制下线', detail, confirmText: '强制下线' }))) return
  await run(d, async () => {
    await kickDevice(d.id)
    done.value.set(d.id, {})
    okResult(`已强制下线：${whose(d)}`)
  }, web)
}

async function wipe(d: AdminDevice): Promise<void> {
  const offline = !d.online || done.value.has(d.id)
  const win = d.platform === 'windows'
  const detail = [
    `在这台设备上登录过的其他账号，聊天记录和文件也会一起删掉${win ? '；几个人各用各的 Windows 账号的除外，每个人的要分别清除' : ''}。没有发出去的消息和草稿也会删掉，不能撤销。另存到文件夹里的文件不会删，服务器上的数据不受影响。`,
    loggedOut.value ? `请先和此人核对是哪一台（最近登录 ${shortTime(d.logged_in_at)}，${d.last_seen_at ? `最近在线 ${shortTime(d.last_seen_at)}` : '没有连上过'}）：正常退出、还在用的也列在这里，清除后下次登录时同样会删掉。` : '',
    loggedOut.value ? `它再连上服务器，或者有人在上面登录时才执行，不论用哪个账号；用别的账号登录的，这里仍显示等待。${win ? '要进原来那个 Windows 账号、用桌面端登录，用浏览器登录的不算。' : ''}` : offline ? '终端现在离线，下次连接或登录时执行。' : '',
    loggedOut.value ? '这台电脑有几行的（换过账号、清过数据），不论是谁的，选最近登录时间最晚的那一行，更早的可能已经作废。拿不准是哪一行的，可以几行都清除；拿不准是不是同一台电脑的，先核对。登录还没失效的不在这里，到“包括离线的”里找。' : '',
    '此人的统一认证登录同时作废，其他内网系统有的也会退出。该操作会写入操作日志。',
  ]
  if (!(await confirmDanger(`删除${whose(d)}（${d.ip || 'IP 未知'}）上的全部本地数据${loggedOut.value ? '' : '，并让它下线'}？`, { title: '清除本地数据', detail, confirmText: '确认清除', typeInput: d.username }))) return
  await run(d, async () => {
    const wipe = await wipeDevice(d.id)
    done.value.set(d.id, { wipe })
    okResult(wipe === 'delivered' ? `清除指令已送达：${whose(d)}` : `清除指令已下达，终端下次连接或登录时执行：${whose(d)}`)
  }, true)
}
</script>

<template>
  <AdminCard
    :title="loggedOut ? '已退出登录的终端' : all ? '已登录的终端' : '在线终端'"
    :sub="sub"
  >
    <template #head>
      <el-input
        v-model.lazy="query.q"
        style="width: 216px"
        placeholder="姓名、工号、IP"
        aria-label="搜索终端"
        maxlength="100"
        clearable
        @clear="query.q = ''"
      >
        <template #prefix>
          <MenuIcon
            name="search"
            :size="16"
          />
        </template>
      </el-input>
      <el-select
        v-model="query.platform"
        style="width: 152px"
        aria-label="终端类型"
        :empty-values="[null, undefined]"
      >
        <el-option
          label="全部终端"
          value=""
        />
        <el-option
          v-for="(label, key) in PLATFORMS"
          :key="key"
          :label="label"
          :value="key"
        />
      </el-select>
      <el-select
        v-model="query.status"
        style="width: 152px"
        aria-label="在线状态"
      >
        <el-option
          label="只看在线"
          value="online"
        />
        <el-option
          label="包括离线的"
          value="all"
        />
        <el-option
          label="已退出登录的"
          value="logged_out"
        >
          已退出登录，电脑上可能还有数据
        </el-option>
      </el-select>
      <el-button
        :disabled="loading || !!busy"
        @click="load"
      >
        刷新
      </el-button>
    </template>
    <AdminTable
      :columns="columns"
      :rows="rows"
      :loading="loading"
      :empty-text="failed ? '终端没有取到，请点“刷新”重试' : filters.q || filters.platform ? '没有符合条件的终端' : loggedOut ? '没有已退出登录、可能还有数据的终端' : all ? '没有已登录的终端' : '现在没有在线的终端'"
    >
      <template #cell-user="{ row }">
        <span class="who"><PersonCell :name="row.user.display_name" /><small>{{ row.username }}</small></span>
      </template>
      <template #cell-platform="{ row }">
        <span
          class="term"
          :title="termOf(row)"
        ><MenuIcon
          :name="iconOf(row.platform)"
          :size="16"
        /><span>{{ termOf(row) }}</span><StatusTag
          v-if="row.current"
          text="本机"
          :dot="false"
        /></span>
      </template>
      <template #cell-ip="{ row }">
        <span class="soft">{{ row.ip || '—' }}</span>
      </template>
      <template #cell-client_version="{ row }">
        <span
          v-if="row.platform !== 'web' && row.client_version"
          class="term"
        >{{ row.client_version }}<StatusTag
          v-if="row.outdated"
          kind="warn"
          text="旧版本"
        /></span>
        <template v-else>
          —
        </template>
      </template>
      <template #cell-logged_in_at="{ row }">
        <span class="soft">{{ shortTime(row.logged_in_at) }}</span>
      </template>
      <template #cell-online="{ row }">
        <span
          v-if="row.current"
          class="soft"
        >正在使用</span>
        <StatusTag
          v-else-if="row.online && !done.has(row.id) && !row.wipe"
          kind="ok"
          text="在线"
        />
        <span
          v-else
          class="soft"
        >{{ loggedOut ? '已退出' : '离线' }}{{ row.last_seen_at ? ` · 最近 ${shortTime(row.last_seen_at)}` : '' }}</span>
      </template>
      <template #cell-ops="{ row }">
        <span
          v-if="row.current"
          class="mine"
        >当前登录的终端</span>
        <StatusTag
          v-else-if="wipeOf(row)"
          :kind="wipeOf(row) === 'delivered' ? 'neutral' : 'info'"
          :text="wipeOf(row) === 'delivered' ? '清除指令已送达' : '等待终端连接后清除'"
        />
        <span
          v-else
          class="ops"
        >
          <StatusTag
            v-if="done.has(row.id)"
            text="已下线"
          />
          <el-button
            v-else-if="!loggedOut"
            link
            type="primary"
            :disabled="!!busy || loading"
            @click="kick(row)"
          >
            强制下线
          </el-button>
          <el-button
            v-if="row.platform !== 'web' && !done.get(row.id)?.gone"
            link
            type="danger"
            :disabled="!!busy || loading"
            @click="wipe(row)"
          >
            清除本地数据
          </el-button>
        </span>
      </template>
    </AdminTable>
    <template #foot>
      <TablePagination
        v-model:page="page"
        :page-size="pageSize"
        :total="counts.total"
        :failed="failed"
        unit="个"
        @change="load"
      >
        <MenuIcon
          name="info"
          :size="14"
        />{{ loggedOut ? '这里不列浏览器端：它不在本地缓存聊天记录。清除指令已送达的不再列出，选“包括离线的”查看。'
          : '浏览器端不在本地缓存聊天记录，只能强制下线。终端离线时，清除指令会在它下次连接或登录时执行；进度选“包括离线的”查看。' }}
      </TablePagination>
    </template>
  </AdminCard>
</template>

<style scoped>
.term { min-width: 0; display: flex; align-items: center; gap: 8px; }
.term > svg { flex: none; color: var(--ink3); }
.term > span:not(.status-tag) { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.who { min-width: 0; display: flex; align-items: center; gap: 8px; }
.who > small { flex: none; font-size: 12px; color: var(--ink3); }
.ops { display: inline-flex; align-items: center; gap: 4px; }
.ops > .el-button + .el-button { margin-left: 0; }
.soft { color: var(--ink2); }
.mine { font-size: 13px; line-height: 20px; color: var(--ink3); }
</style>
