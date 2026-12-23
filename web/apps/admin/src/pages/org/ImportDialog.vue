<script setup lang="ts">
/**
 * Excel 批量导入（原型 AdminUsers 的弹窗；接口 docs/api/http/admin.md「Excel 导入」）：
 * 选文件 → 逐行检查 → 确认写入 → 下载初始密码。写入在服务端进行，关掉弹窗不影响；
 * 初始密码只能在 30 分钟内下载一次，所以记住这次导入的编号，刷新页面后重新打开还能接着看、接着下载。
 */
import { ApiError } from '@im/core'
import type { AdminImport } from '@im/protocol'
import { computed, onBeforeUnmount, ref } from 'vue'
import { confirmImport, downloadIssues, downloadPasswords, downloadTemplate, getImport, uploadImport } from '../../api/import'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminTable, NoteBar, StatusTag, confirmDanger, failResult, okResult } from '../../components/common'
import { clockOf, fileSize } from '../../format'

const props = withDefaults(defineProps<{ pollMs?: number }>(), { pollMs: 2000 })
const emit = defineEmits<{ imported: [] }>()

const KEY = 'im-admin-import'
const MAX_BYTES = 10 * 1024 * 1024
/** 问题可能有上万条，页面只列前面的，完整的下载清单看。 */
const SHOWN = 100

const visible = ref(false)
const current = ref<AdminImport>()
const error = ref('')
const busy = ref(false)
const input = ref<HTMLInputElement>()
let timer: ReturnType<typeof setTimeout> | undefined

const status = computed(() => current.value?.status)
const issues = computed(() => (current.value?.issues ?? []).slice(0, SHOWN).map((i, n) => ({ ...i, key: n })))
const canDownload = computed(() => status.value === 'done' && !!current.value?.result?.passwords_available)
const until = computed(() => (current.value?.result?.passwords_expire_at ? `${clockOf(new Date(current.value.result.passwords_expire_at))} 前` : '30 分钟内'))

function take(v: AdminImport | undefined): void {
  current.value = v
  clearTimeout(timer)
  if (v && (v.status === 'importing' || (v.status === 'done' && v.result?.passwords_available))) sessionStorage.setItem(KEY, String(v.id))
  else sessionStorage.removeItem(KEY)
  if (v?.status === 'importing') timer = setTimeout(() => void poll(v.id), props.pollMs)
}
onBeforeUnmount(() => clearTimeout(timer))

async function poll(id: number): Promise<void> {
  try {
    take(await getImport(id))
    if (status.value !== 'done') return
    emit('imported')
    if (!visible.value) okResult(`已导入 ${current.value?.result?.created_users} 人，请重新打开“Excel 批量导入”下载初始密码`)
  } catch (e) {
    // 连不上时继续等；导入没有了、没有权限时不再查
    if (e instanceof ApiError && e.status >= 400 && e.status < 500) {
      take(undefined)
      failResult(e)
    } else timer = setTimeout(() => void poll(id), props.pollMs)
  }
}

async function show(): Promise<void> {
  visible.value = true
  error.value = ''
  const id = Number(sessionStorage.getItem(KEY))
  if (current.value || !id) return
  take(await getImport(id).catch(() => undefined))
}

/** 执行一步；失败的原因显示在弹窗里。 */
async function run(work: () => Promise<void>): Promise<void> {
  busy.value = true
  error.value = ''
  try {
    await work()
  } catch (e) {
    error.value = e instanceof ApiError ? e.msg : '操作失败，请重试'
  } finally {
    busy.value = false
  }
}

const pick = (file: File | null | undefined): Promise<void> => run(async () => {
  if (input.value) input.value.value = '' // 改好后还能选同一个文件
  if (!file) return
  if (!/\.xlsx$/i.test(file.name)) throw new ApiError(0, 'import_bad_file', '请选择 .xlsx 文件，可以先下载导入模板')
  if (file.size > MAX_BYTES) throw new ApiError(0, 'import_bad_file', '文件超过 10 MB，请分成几个文件导入')
  take(undefined)
  take(await uploadImport(file))
})

const confirm = (): Promise<void> => run(async () => {
  try {
    take(await confirmImport(current.value!.id))
  } catch (e) {
    if (e instanceof ApiError && e.code === 'import_expired') take(undefined)
    throw e
  }
})

const passwords = (): Promise<void> => run(async () => {
  const v = current.value!
  try {
    await downloadPasswords(v.id)
    okResult('已下载初始密码，请妥善保存')
  } finally {
    // 下载过或过期了：以服务端说的为准
    take(await getImport(v.id).catch(() => v))
  }
})

async function save(work: () => Promise<string>): Promise<void> {
  await work().catch(failResult)
}

async function close(): Promise<void> {
  if (canDownload.value) {
    const detail = `${until.value}还可以重新打开“Excel 批量导入”下载，过后只能逐个重置密码。`
    if (!(await confirmDanger('初始密码还没有下载，先关闭？', { title: '还没有下载初始密码', detail, confirmText: '先关闭' }))) return
  } else if (status.value !== 'importing') take(undefined)
  visible.value = false
}

defineExpose({ show })
</script>

<template>
  <el-dialog
    :model-value="visible"
    title="Excel 批量导入"
    width="640px"
    align-center
    append-to-body
    :close-on-click-modal="false"
    @update:model-value="close"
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
        @change="pick(input?.files?.[0])"
      >
      <NoteBar
        v-if="error"
        kind="bad"
      >
        {{ error }}
      </NoteBar>

      <button
        v-if="!current"
        type="button"
        class="drop"
        :disabled="busy"
        @click="input?.click()"
        @dragover.prevent
        @drop.prevent="pick($event.dataTransfer?.files[0])"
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
            v-if="status !== 'importing' && !canDownload"
            :loading="busy"
            @click="input?.click()"
          >
            重新选择
          </el-button>
        </div>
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
            初始密码清单只能下载一次，请在 {{ until }}下载，再当面或经内部渠道交给本人。首次登录要先改密码。
          </NoteBar>
        </template>
        <template v-else>
          <div class="sum">
            <span><b class="ok">{{ current.ok_rows }}</b>行可导入</span>
            <span><b class="bad">{{ current.error_rows }}</b>行有错误，不导入</span>
            <span><b class="warn">{{ current.confirm_rows }}</b>行需确认，默认跳过</span>
            <span v-if="current.new_depts"><b>{{ current.new_depts }}</b>个部门将新建</span>
          </div>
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
          <p v-if="current.issues.length > SHOWN">
            共 {{ current.issues.length }} 个问题，这里只列出前 {{ SHOWN }} 个，完整的请下载问题清单。
          </p>
        </template>
      </template>
    </div>

    <template #footer>
      <el-button
        v-if="current?.issues.length && status !== 'expired'"
        text
        @click="save(() => downloadIssues(current!.id))"
      >
        <MenuIcon
          name="download"
          :size="16"
        />下载问题清单
      </el-button>
      <span style="flex: 1" />
      <el-button @click="close">
        {{ status === 'importing' || status === 'done' ? '关闭' : '取消' }}
      </el-button>
      <el-button
        v-if="canDownload"
        type="primary"
        :loading="busy"
        @click="passwords"
      >
        下载初始密码
      </el-button>
      <el-button
        v-else-if="status === 'checked' || status === 'importing'"
        type="primary"
        :loading="busy || status === 'importing'"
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
