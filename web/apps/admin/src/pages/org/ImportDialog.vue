<script setup lang="ts">
/**
 * Excel 批量导入（原型 AdminUsers 的弹窗；接口 docs/api/http/admin.md「Excel 导入」）：
 * 选文件 → 逐行检查 → 确认写入 → 下载初始密码。写入在服务端进行，关掉弹窗不影响。
 * 初始密码只能在 30 分钟内取一次，丢了只能给这批人重置，所以：
 * - 发确认之前就记下导入编号（按登录的人分开，只记编号），刷新页面、关掉浏览器再打开都能接着看；
 *   只有服务端说没有这条记录、没有权限时才丢掉编号，其余出错都留着再查；
 * - 清单取到后留在页面里，管理员点“已保存”才清掉。
 */
import { ApiError } from '@im/core'
import type { AdminImport } from '@im/protocol'
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import type { FileResult } from '../../api/fetch'
import { saveFile } from '../../api/http'
import { confirmImport, downloadIssues, downloadTemplate, fetchPasswords, getImport, uploadImport } from '../../api/import'
import { useAuthStore } from '../../auth'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminTable, NoteBar, StatusTag, confirmDanger, failResult, okResult } from '../../components/common'
import { clockOf, fileSize } from '../../format'
import { useWide } from '../../useWide'

const props = withDefaults(defineProps<{ pollMs?: number }>(), { pollMs: 2000 })
const emit = defineEmits<{ imported: [] }>()

const MAX_BYTES = 10 * 1024 * 1024
/** 问题可能有上万条，页面只列前面的，完整的下载清单看。 */
const SHOWN = 100
/** 查进度连续几次没查到，就在弹窗里说明。 */
const MISSES = 3

/** 清单拿不到时怎么补救；写的是当前屏幕宽度下能做到的办法（窄屏没有来源筛选和批量重置）。 */
const wide = useWide()
const resetHint = computed(() => `请给他们重置密码：在人员列表按状态“待激活”筛选，“账号来源”是“Excel 导入”的就是导入的人（以前导入、还没登录过的也在里面，只选这次的），${wide.value ? '选中后批量重置' : '在每个人的“…”菜单里重置'}。`)

const visible = ref(false)
const current = ref<AdminImport>()
/** 还没查到状态的导入编号：查清之前不能选文件，也不能再点确认。 */
const unknown = ref(0)
/** 没查到的原因：登录失效时重试没有用，要说出来。 */
const why = ref('')
/** 正在写入、暂时查不到进度时的原因。 */
const stuck = ref('')
/** 取到的初始密码清单。 */
const passwordFile = shallowRef<FileResult>()
const error = ref('')
/** 正在做哪一步。 */
const busy = ref<'' | 'check' | 'confirm' | 'passwords' | 'query'>('')
const input = ref<HTMLInputElement>()
let timer: ReturnType<typeof setTimeout> | undefined
let alive = true
let misses = 0

const status = computed(() => current.value?.status)
/** 导入完成后只列写入时才跳过的：检查时就有问题的已经看过了。 */
const late = computed(() => (status.value === 'done' ? (current.value?.result?.late_issues ?? []) : []))
const lateRows = computed(() => new Set(late.value.filter((i) => i.sheet === 'users').map((i) => i.row)).size)
const problems = computed(() => (status.value === 'checked' || status.value === 'importing' ? current.value!.issues : late.value))
const issues = computed(() => problems.value.slice(0, SHOWN).map((i, n) => ({ ...i, key: n })))
const canDownload = computed(() => status.value === 'done' && !!current.value?.result?.passwords_available)
/** 已经导入，清单却不能再下载，这里也没有。 */
const lost = computed(() => status.value === 'done' && !!current.value?.result?.created_users && !canDownload.value && !passwordFile.value)
const until = computed(() => (current.value?.result?.passwords_expire_at ? `${clockOf(new Date(current.value.result.passwords_expire_at))} 前` : '30 分钟内'))
/** 这两步做到一半不能关弹窗。 */
const locked = computed(() => busy.value === 'confirm' || busy.value === 'passwords')

const KEY = `im-admin-import:${useAuthStore().identity?.id ?? 0}`
/** 还没看完的导入，用逗号分开：几个标签页各导入各的，都要能找回来。 */
const savedIds = (): number[] => (localStorage.getItem(KEY) ?? '').split(',').map(Number).filter(Boolean)
/** 这个页面最近一次的；重新打开时先看它，没有再看别的页面留下的。 */
let mine = 0
const savedId = (): number | undefined => savedIds().find((id) => id === mine) ?? savedIds()[0]
function keep(id: number): void {
  mine = id
  localStorage.setItem(KEY, [...new Set([...savedIds(), id])].join())
}
/** 只忘掉这一次的。 */
function forget(id?: number): void {
  const rest = savedIds().filter((x) => x !== id)
  if (rest.length) localStorage.setItem(KEY, rest.join())
  else localStorage.removeItem(KEY)
}

function take(v: AdminImport | undefined): void {
  const id = v?.id ?? (unknown.value || current.value?.id)
  current.value = v
  unknown.value = 0
  stuck.value = ''
  misses = 0
  clearTimeout(timer)
  if (!v || v.status === 'expired' || (v.status === 'done' && !v.result?.passwords_available && !v.result?.late_issues?.length)) forget(id)
  else if (v.status !== 'checked') keep(v.id) // 失败的、写入时又有跳过的也留着，管理员看过才清
  if (v?.status === 'importing') wait(v.id)
}
const wait = (id: number, times = 1): void => void (timer = setTimeout(() => void poll(id), props.pollMs * times))
onBeforeUnmount(() => {
  alive = false
  clearTimeout(timer)
})

/** 记录没有了、没有权限：不用再查了。 */
const gone = (e: unknown): boolean => e instanceof ApiError && (e.status === 403 || e.status === 404)

const expired = (e: unknown): e is ApiError => e instanceof ApiError && e.status === 401

async function poll(id: number): Promise<void> {
  let v: AdminImport | undefined
  try {
    v = await getImport(id)
  } catch (e) {
    if (!alive) return
    if (!gone(e)) {
      if (++misses >= MISSES || expired(e)) stuck.value = e instanceof ApiError ? e.msg : '连不上服务器'
      return wait(id, 3) // 断网、限流、服务出错：隔久一点接着查
    }
    failResult(e)
  }
  if (!alive) return
  take(v)
  if (status.value === 'done') emit('imported')
  if (visible.value) return
  const n = v?.result?.created_users
  if (status.value === 'done' && n) okResult(`已导入 ${n} 人，请重新打开“Excel 批量导入”下载初始密码`)
  if (status.value === 'done' && !n) failResult('没有新建人员：检查后数据有变化，每一行都有问题。重新打开“Excel 批量导入”可以看是哪几行')
  if (status.value === 'failed') failResult(`没有导入任何人员：${v?.error || '写入时出错'}。重新打开“Excel 批量导入”可以再试`)
}

/** 查一次导入现在的状态；没查到就停在“没有取到”，由管理员重试。 */
async function query(id: number): Promise<void> {
  unknown.value = id
  try {
    take(await getImport(id))
  } catch (e) {
    why.value = expired(e) ? e.msg : ''
    if (!gone(e)) return
    take(undefined)
    throw e
  }
  if (status.value === 'done') emit('imported')
}

/** 执行一步；失败的原因显示在弹窗里。 */
async function run(step: typeof busy.value, work: () => Promise<void>): Promise<void> {
  busy.value = step
  error.value = ''
  try {
    await work()
  } catch (e) {
    error.value = e instanceof ApiError ? e.msg : '操作失败，请重试'
  } finally {
    busy.value = ''
  }
}
const retry = (): Promise<void> => run('query', () => query(unknown.value))

async function show(): Promise<void> {
  if (!visible.value) passwordFile.value = undefined // 收起的动画还没放完又打开
  visible.value = true
  if (busy.value || status.value === 'importing') return
  const id = savedId()
  if (id) return run('query', () => query(id))
  take(undefined)
  error.value = ''
}

const pick = (files: FileList | null | undefined): Promise<void> => run('check', async () => {
  const file = files?.[0]
  const many = (files?.length ?? 0) > 1
  if (input.value) input.value.value = '' // 改好后还能选同一个文件
  if (!file) return
  if (many) throw new ApiError(0, 'import_bad_file', '一次只能导入一个文件')
  if (!/\.xlsx$/i.test(file.name)) throw new ApiError(0, 'import_bad_file', '请选择 .xlsx 文件，可以先下载导入模板')
  if (file.size > MAX_BYTES) throw new ApiError(0, 'import_bad_file', '文件超过 10 MB，请分成几个文件导入')
  take(undefined)
  take(await uploadImport(file))
})

/** 重新选择文件会丢掉上一次的结果，没下载密码的先提醒。 */
async function again(): Promise<void> {
  const ok = !canDownload.value || (await confirmDanger('上一次导入的初始密码还没有下载。', {
    title: '还没有下载初始密码', detail: '选了新文件后，这里不能再下载，只能给那批人重置密码。', confirmText: '重新选择',
  }))
  if (ok) input.value?.click()
}

const confirm = (): Promise<void> => run('confirm', async () => {
  const { id } = current.value!
  keep(id) // 响应可能收不到，先记下
  try {
    take(await confirmImport(id))
  } catch (e) {
    // 没通过、没有权限、别人正在导入：肯定没有开始写入；其余的可能已经在写了，以查到的状态为准
    if (e instanceof ApiError && [400, 403, 409].includes(e.status)) {
      forget(id)
      throw e
    }
    await query(id)
    if (!unknown.value && status.value === 'checked') throw e
  }
})

const passwords = (): Promise<void> => run('passwords', async () => {
  const v = current.value!
  let file: FileResult
  try {
    file = await fetchPasswords(v.id)
  } catch (e) {
    await query(v.id)
    if (unknown.value) return
    if (canDownload.value) throw e
    // 怎么补救写在下面固定的那一条里
    throw new ApiError(0, 'passwords_unavailable', e instanceof ApiError && e.status === 410 ? '初始密码清单已经下载过，或者超过了 30 分钟' : '初始密码清单没有收到，服务端已经删除')
  }
  passwordFile.value = file
  take({ ...v, result: { ...v.result!, passwords_available: false } })
  saveFile(file)
})

async function save(work: () => Promise<string>): Promise<void> {
  await work().catch(failResult)
}

/** 还有没拿到手的初始密码时先问；点“取消”弹窗留着。 */
async function mayClose(): Promise<boolean> {
  if (passwordFile.value) {
    return confirmDanger('还没有确认初始密码清单已经保存，仍要关闭？', { title: '确认已经保存', detail: '关闭后页面不再保留这份清单，服务端也已经删除，丢了只能给这批人重置密码。', confirmText: '仍要关闭' })
  }
  if (!canDownload.value) return true
  return confirmDanger('初始密码还没有下载，先关闭？', { title: '还没有下载初始密码', detail: `${until.value}还可以重新打开“Excel 批量导入”下载，过后只能给这批人重置密码。`, confirmText: '先关闭' })
}

/** 右上角、Esc 和底部按钮都走这里。 */
async function close(): Promise<void> {
  if (!locked.value && (await mayClose())) leave()
}
function leave(): void {
  visible.value = false // 清单等弹窗收起来再清，不然收起时会闪出“不能再下载”
  if ((status.value === 'failed' || (status.value === 'done' && !canDownload.value)) && !unknown.value) forget(current.value?.id) // 这次没查到的不算看过
}

/** unsaved：正在取初始密码清单，或者取到了还没有确认保存。 */
defineExpose({ show, unsaved: computed(() => busy.value === 'passwords' || (visible.value && !!passwordFile.value)) })
</script>

<template>
  <el-dialog
    v-model="visible"
    title="Excel 批量导入"
    width="640px"
    align-center
    append-to-body
    :close-on-click-modal="false"
    :before-close="close"
    @closed="passwordFile = undefined"
  >
    <div class="body">
      <p>
        按模板填写：姓名、工号、手机号、部门、职务为必填；一人属于多个部门时用“、”分隔，第一个为主部门。只新建人员，不会修改已有人员。
        <el-button
          link
          type="primary"
          @click="save(downloadTemplate)"
        >
          下载导入模板
        </el-button>
      </p>
      <input
        ref="input"
        type="file"
        accept=".xlsx"
        hidden
        aria-label="导入文件"
        @change="pick(input?.files)"
      >
      <NoteBar
        v-if="error"
        kind="bad"
      >
        {{ error }}
      </NoteBar>

      <NoteBar
        v-if="unknown"
        :kind="busy ? 'info' : 'warn'"
      >
        {{ busy ? '正在取上次导入的结果…' : `没有取到上次导入的结果${why ? `：${why}` : '，可能是网络或服务暂时不通'}。` }}
        <template
          v-if="!busy"
          #extra
        >
          <el-button
            size="small"
            @click="retry"
          >
            重试
          </el-button>
        </template>
      </NoteBar>

      <button
        v-else-if="!current"
        type="button"
        class="drop"
        :disabled="!!busy"
        @click="input?.click()"
        @dragover.prevent
        @drop.prevent="busy || pick($event.dataTransfer?.files)"
      >
        <MenuIcon
          name="upload"
          :size="20"
        /><b>{{ busy ? '正在检查…' : '选择或拖入 Excel 文件' }}</b><small>.xlsx，最大 10 MB，最多 5000 行；先检查，确认后才写入</small>
      </button>

      <template v-else>
        <div class="file">
          <span class="type">XLS</span>
          <span class="name"><b>{{ current.file_name }}</b><small>{{ fileSize(current.file_size) }} · 共 {{ current.user_rows }} 行 · {{ { checked: '检查完成', importing: '正在写入', done: '已导入', failed: '导入失败', expired: '检查结果已过期' }[current.status] ?? current.status }}</small></span>
          <el-button
            v-if="status !== 'importing' && !passwordFile"
            :disabled="!!busy"
            @click="again"
          >
            重新选择
          </el-button>
        </div>
        <NoteBar
          v-if="stuck"
          kind="warn"
        >
          暂时查不到进度：{{ stuck }}。写入在服务器上进行，不受影响；这里会接着查。
        </NoteBar>
        <NoteBar
          v-if="status === 'failed'"
          kind="bad"
        >
          没有导入任何人员：{{ current.error || '写入时出错' }}。可以重新选择文件再试。
        </NoteBar>
        <NoteBar
          v-else-if="status === 'expired'"
          kind="warn"
        >
          检查结果只保留 30 分钟，请重新选择文件。
        </NoteBar>
        <template v-else-if="status === 'done' && current.result">
          <NoteBar kind="ok">
            已新建 {{ current.result.created_users }} 人{{ current.result.created_depts ? `、${current.result.created_depts} 个部门` : '' }}{{ current.result.skipped_rows ? `，跳过 ${current.result.skipped_rows} 行` : '' }}。
          </NoteBar>
          <NoteBar
            v-if="canDownload"
            kind="warn"
          >
            初始密码清单只能下载一次，请在 {{ until }}下载，再当面或经内部渠道交给本人。
          </NoteBar>
          <NoteBar
            v-else-if="passwordFile"
            kind="warn"
          >
            已下载“{{ passwordFile.name }}”，请看一下文件在不在。没有存下来可以再保存一次；关闭后页面不再保留，服务端也已经删除。
          </NoteBar>
          <NoteBar
            v-else-if="lost"
            kind="warn"
          >
            初始密码清单不能再下载（已下载过、超过 30 分钟或没有收到）。没有拿到的，{{ resetHint }}
          </NoteBar>
          <NoteBar
            v-if="late.length"
            kind="warn"
          >
            检查后数据有变化，{{ lateRows ? `又有 ${lateRows} 行没有导入` : '有的部门没有新建' }}。可以下载问题清单，改好后直接上传。
          </NoteBar>
        </template>
        <template v-else>
          <div class="sum">
            <span><b class="ok">{{ current.ok_rows }}</b>行可导入</span>
            <span><b class="bad">{{ current.error_rows }}</b>行有错误，不导入</span>
            <span><b class="warn">{{ current.confirm_rows }}</b>行需确认，默认跳过</span>
            <span v-if="current.new_depts"><b>{{ current.new_depts }}</b>个部门将新建</span>
          </div>
        </template>
        <div
          v-if="issues.length"
          class="issues"
        >
          <AdminTable
            row-key="key"
            :columns="[{ prop: 'row', label: '行号', width: 104, slot: true, tooltip: false }, { prop: 'name', label: '姓名', width: 104 }, { prop: 'msg', label: '问题', minWidth: 200, tooltip: false }, { prop: 'level', label: '处理', width: 112, slot: true }]"
            :rows="issues"
          >
            <template #cell-row="{ row }">
              {{ row.sheet === 'depts' ? '部门表 ' : '' }}第 {{ row.row }} 行
            </template>
            <template #cell-level="{ row }">
              <StatusTag v-bind="row.level === 'error' ? { kind: 'bad', text: '不导入' } : { kind: 'warn', text: '跳过' }" />
            </template>
          </AdminTable>
        </div>
        <p v-if="problems.length > SHOWN">
          共 {{ problems.length }} 个问题，这里只列出前 {{ SHOWN }} 个，完整的请下载问题清单。
        </p>
      </template>
    </div>

    <template #footer>
      <el-button
        v-if="!unknown && (current?.issues.length || late.length) && status !== 'expired'"
        text
        @click="save(() => downloadIssues(current!.id))"
      >
        <MenuIcon
          name="download"
          :size="16"
        />下载问题清单
      </el-button>
      <span style="flex: 1" />
      <el-button
        v-if="passwordFile"
        @click="saveFile(passwordFile)"
      >
        再保存一次
      </el-button>
      <el-button
        v-else
        :disabled="locked"
        @click="close"
      >
        {{ unknown || status === 'importing' || status === 'done' ? '关闭' : '取消' }}
      </el-button>
      <el-button
        v-if="passwordFile"
        type="primary"
        @click="leave"
      >
        已保存，关闭
      </el-button>
      <el-button
        v-else-if="canDownload && !unknown"
        type="primary"
        :loading="!!busy"
        @click="passwords"
      >
        下载初始密码
      </el-button>
      <el-button
        v-else-if="!unknown && (status === 'checked' || status === 'importing')"
        type="primary"
        :loading="!!busy || status === 'importing'"
        :disabled="!current?.ok_rows"
        @click="confirm"
      >
        {{ status === 'importing' ? '正在导入' : `导入 ${current?.ok_rows} 人` }}
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.body { display: flex; flex-direction: column; gap: 16px; }
p { margin: 0; font-size: 13px; line-height: 20px; color: var(--ink2); }
.drop { padding: 32px 16px; border: 1px dashed var(--ctl-ln); border-radius: var(--r-card); background: var(--th); display: flex; flex-direction: column; align-items: center; gap: 6px; font: inherit; color: var(--ink2); cursor: pointer; }
.drop:hover { background: var(--hv); }
.drop b { font-size: 14px; line-height: 22px; font-weight: 500; color: var(--ink); }
small { font-size: 12px; line-height: 18px; color: var(--ink3); }
.file { padding: 12px 12px 12px 16px; border: 1px solid var(--card-ln); border-radius: var(--r-card); background: var(--card); display: flex; align-items: center; gap: 12px; }
.type { flex: none; width: 32px; height: 32px; border-radius: 8px; background: var(--ok-bg); color: var(--ok-tx); font-size: 10px; line-height: 32px; font-weight: 700; text-align: center; }
.name { flex: 1; min-width: 0; display: flex; flex-direction: column; }
.name b { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 14px; line-height: 22px; font-weight: 500; color: var(--ink); }
.sum { display: flex; flex-wrap: wrap; gap: 4px 24px; font-size: 13px; line-height: 24px; }
.sum b { margin-right: 4px; font-size: 16px; font-weight: 700; color: var(--ink); font-variant-numeric: tabular-nums; }
.sum .ok { color: var(--ok-tx); }
.sum .bad { color: var(--bad-tx); }
.sum .warn { color: var(--warn-tx); }
.issues :deep(.el-table td .cell) { padding-top: 10px; padding-bottom: 10px; }
.issues { max-height: 320px; overflow: auto; border: 1px solid var(--card-ln); border-radius: var(--r-card); }
</style>
