<script setup lang="ts">
/**
 * 消息与文件设置（原型 AdminSystem；接口 docs/api/http/admin.md「消息与文件设置」）。
 * 保存接口整份替换，所以保存前和最新的合并（见 api/merge.ts）；会删除数据的修改先预估影响，再二次确认。
 * 原型里的“客户端版本与升级”“客户端下载页”不在这里：安装包随离线包升级，不在后台上传（docs/api/http/client.md）。
 */
import type { AdminMessageSettings, AdminMessageSettingsResponse } from '@im/protocol'
import { computed, onMounted, ref } from 'vue'
import { reasonOf } from '../../api/http'
import { changedByOthers, merge } from '../../api/merge'
import { getMessages, previewRetention, putMessages } from '../../api/settings'
import MenuIcon from '../../components/MenuIcon.vue'
import { AdminCard, AdminPage, SegButtons, UnitInput, confirmDanger, failResult, okResult } from '../../components/common'
import { EXTENSIONS_MAX, LOG_MONTHS_MIN, QUOTA_MAX, SETTING_NAMES, applyPatch, losses, shortened, splitTypes, toForm, typesProblem, type SettingsForm } from './messageSettings'
import SettingRow from './SettingRow.vue'
import SpaceList from './SpaceList.vue'

const KEEP = [{ key: false, label: '不清理' }, { key: true, label: '按期限清理' }]
const TYPE_RULES = [{ key: 'blacklist', label: '禁止列出的' }, { key: 'whitelist', label: '只允许列出的' }]
const TYPED = '按期限清理'

/** 打开（或上次保存）时的内容；form 是正在改的。 */
const base = ref<SettingsForm>()
const form = ref<SettingsForm>()
const defaults = ref<SettingsForm>()
/** 单文件上限按哪个单位填：整 GB 的用 GB。 */
const inGB = ref(true)
const loading = ref(false)
/** 点过保存以后才说名单哪里不对。 */
const checked = ref(false)

const problem = computed(() => (form.value ? typesProblem(form.value.types) : ''))
/** 要提交的内容：名单整理过再比；操作日志关着的时候，月数不算修改。 */
const mine = computed(() => form.value && {
  ...form.value, types: { rule: form.value.types.rule, text: splitTypes(form.value.types.text).join(', ') },
  logs: form.value.logs.enabled ? form.value.logs : { ...base.value!.logs, enabled: false },
})
const dirty = computed(() => !!base.value && !!mine.value && !!merge(base.value, mine.value, base.value).patch)
/** 清空的时候先是空的（不能当成 0），离开输入框才变成最小值。 */
const fileGB = computed({ get: () => form.value!.fileMB && Math.ceil(form.value!.fileMB / 1024), set: (v) => (form.value!.fileMB = v && v * 1024) })
/** 换成 GB 填之前的 MB 数，和换过去以后的：没有再改就换回来时，还原成原来的。 */
let switched: { from: number; to: number } | undefined
function switchUnit(): void {
  const f = form.value!
  if (!inGB.value) {
    switched = { from: f.fileMB, to: fileGB.value * 1024 }
    f.fileMB = switched.to
  } else if (switched?.to === f.fileMB) f.fileMB = switched.from
  inGB.value = !inGB.value
}

function fill(from: SettingsForm): void {
  form.value = { ...from, types: { ...from.types }, messages: { ...from.messages }, files: { ...from.files }, logs: { ...from.logs } }
  switched = undefined
  inGB.value = from.fileMB % 1024 === 0
}
function show(res: AdminMessageSettingsResponse): void {
  base.value = toForm(res.settings)
  defaults.value = toForm(res.defaults)
  fill(base.value)
  checked.value = false
}

async function run(work: () => Promise<void>): Promise<void> {
  loading.value = true
  try {
    await work()
  } catch (e) {
    failResult(reasonOf(e, { invalid: '有的设置不符合要求，没有保存', out_of_range: '有的数字超出允许的范围，没有保存' }))
  } finally {
    loading.value = false
  }
}
const load = (): Promise<void> => run(async () => show(await getMessages()))
onMounted(load)

/** 和最新的合并，表单换成合并后的，返回要提交的内容；两边改了同一项，或者确认过以后又变了（confirmed），说明以后返回 undefined。 */
function pending(latest: AdminMessageSettings, confirmed = false): AdminMessageSettings | undefined {
  const merged = merge(base.value!, mine.value!, toForm(latest))
  base.value = toForm(latest)
  fill(merged.next)
  if (!merged.clash.length && !confirmed) return applyPatch(latest, merged.patch ?? {})
  failResult(changedByOthers('消息与文件设置', merged, (k) => SETTING_NAMES[k]))
  return undefined
}

/** 会删除数据时说清楚删什么、删多少；没有就直接过。 */
async function confirmLosses(latest: AdminMessageSettings, next: AdminMessageSettings): Promise<boolean> {
  const req = shortened(latest, next)
  const preview = req && (await previewRetention(req))
  const lines = losses(latest, next, preview)
  if (!lines.length) return true
  // 操作日志要运维另外执行命令才会删；其余的到时间自动删，输入文字才能确认
  const auto = !!preview || next.trash_keep_days < latest.trash_keep_days
  return confirmDanger('保存后会删除下面的数据，不能恢复：', { title: '确认清理期限', detail: lines, confirmText: '保存设置', typeInput: auto ? TYPED : undefined })
}

async function save(): Promise<void> {
  checked.value = true
  if (problem.value) return failResult(problem.value)
  await run(async () => {
    const latest = (await getMessages()).settings
    const next = pending(latest)
    if (!next || !(await confirmLosses(latest, next))) return
    // 预估和确认要花时间，提交前再核对一次：这期间别人改过，确认的内容就不算数了
    const now = (await getMessages()).settings
    if (JSON.stringify(now) !== JSON.stringify(latest)) return void pending(now, true)
    show(await putMessages(next)) // 提交的就是确认过的那一份，不重新读表单
    okResult('消息与文件设置已保存')
  })
}

function restore(): void {
  if (!defaults.value) return
  fill(defaults.value)
  okResult(dirty.value ? '已填入默认设置，保存后生效' : '现在就是默认设置')
}
</script>

<template>
  <AdminPage
    title="消息与文件设置"
    desc="撤回时限、群成员上限、文件大小和类型、空间容量、数据保留期限。所有修改写入操作日志。"
  >
    <template #actions>
      <el-button
        :disabled="!form || loading"
        @click="restore"
      >
        恢复默认
      </el-button>
      <el-button
        type="primary"
        :loading="loading && !!form"
        :disabled="!dirty"
        @click="save"
      >
        保存设置
      </el-button>
    </template>
    <AdminCard v-if="!form">
      <div
        v-loading="loading"
        class="empty"
      >
        <template v-if="!loading">
          消息与文件设置没有取到
          <el-button @click="load">
            重新加载
          </el-button>
        </template>
      </div>
    </AdminCard>
    <div
      v-else
      class="cols"
      :inert="loading || undefined"
    >
      <div class="col">
        <AdminCard title="消息">
          <SettingRow
            title="撤回时限"
            desc="发送者在时限内可撤回自己的消息"
          >
            <UnitInput
              v-model="form.recall"
              :min="1"
              :max="1440"
              unit="分钟"
              label="撤回时限（分钟）"
            />
          </SettingRow>
          <SettingRow
            title="群主和群管理员"
            desc="可随时撤回群内任何人的消息，不受时限限制"
            fixed
          />
          <SettingRow
            title="群成员上限"
            desc="建群和加人时检查，部门群不受限制；调低后，已经超过的群只是不能再加人"
          >
            <UnitInput
              v-model="form.group"
              :min="50"
              :max="1000"
              unit="人"
              label="群成员上限（人）"
            />
          </SettingRow>
          <SettingRow
            title="撤回后的原内容"
            desc="仍在服务器上存档，不再对任何人显示；会话中显示“某某撤回了一条消息”"
            fixed
          />
        </AdminCard>
        <AdminCard title="文件">
          <SettingRow
            title="单文件上限"
            desc="聊天和文件库共用，最大 4 GB"
          >
            <el-button
              link
              type="primary"
              @click="switchUnit"
            >
              按 {{ inGB ? 'MB' : 'GB' }} 填
            </el-button>
            <UnitInput
              v-if="inGB"
              v-model="fileGB"
              :min="1"
              :max="4"
              unit="GB"
              label="单文件上限（GB）"
            />
            <UnitInput
              v-else
              v-model="form.fileMB"
              :min="1"
              :max="4096"
              unit="MB"
              label="单文件上限（MB）"
            />
          </SettingRow>
          <SettingRow
            v-for="q in [{ key: 'dept', name: '部门空间', desc: '新部门自动建空间时使用，已有的在下面“全部空间”里调整' }, { key: 'groupSpace', name: '群空间', desc: '群主开启群空间时使用' }, { key: 'personal', name: '个人空间', desc: '每人第一次使用个人空间时使用' }] as const"
            :key="q.key"
            :title="`${q.name}默认容量`"
            :desc="q.desc"
          >
            <UnitInput
              v-model="form[q.key]"
              :min="1"
              :max="QUOTA_MAX"
              unit="GB"
              :label="`${q.name}默认容量（GB）`"
            />
          </SettingRow>
          <SettingRow
            title="回收站保留"
            desc="文件库里删除的文件，到期后彻底删除"
          >
            <UnitInput
              v-model="form.trash"
              :min="1"
              :max="365"
              unit="天"
              label="回收站保留（天）"
            />
          </SettingRow>
        </AdminCard>
      </div>
      <div class="col">
        <AdminCard title="数据保留">
          <template #head>
            <span class="tip"><MenuIcon
              name="info"
              :size="14"
            />默认不清理。聊天消息和文件开启后每天 01:00 清理，每次清理写入操作日志。</span>
          </template>
          <SettingRow
            title="聊天消息"
            desc="按消息发送时间计算"
            :warn="form.messages.enabled ? '到期消息和其中的图片、文件从服务器删除，各终端的本地缓存同步清除，不能恢复' : ''"
          >
            <UnitInput
              v-if="form.messages.enabled"
              v-model="form.messages.keep_years"
              :min="1"
              :max="30"
              prefix="保留"
              unit="年"
              label="聊天消息保留年数"
            />
            <SegButtons
              v-model="form.messages.enabled"
              :options="KEEP"
              label="聊天消息保留"
            />
          </SettingRow>
          <SettingRow
            title="聊天文件"
            desc="按上传时间计算；所在消息先到期时随消息删除。文件库和公告附件不清理"
            :warn="form.files.enabled ? '到期文件从服务器删除，各终端的本地缓存同步清除，不能恢复' : ''"
          >
            <UnitInput
              v-if="form.files.enabled"
              v-model="form.files.keep_years"
              :min="1"
              :max="30"
              prefix="保留"
              unit="年"
              label="聊天文件保留年数"
            />
            <SegButtons
              v-model="form.files.enabled"
              :options="KEEP"
              label="聊天文件保留"
            />
          </SettingRow>
          <SettingRow
            title="操作日志"
            :desc="`最少保留 ${LOG_MONTHS_MIN} 个月；到期的由运维在服务器上用命令清理`"
          >
            <UnitInput
              v-if="form.logs.enabled"
              v-model="form.logs.months"
              :min="LOG_MONTHS_MIN"
              :max="600"
              prefix="保留"
              unit="个月"
              label="操作日志保留月数"
            />
            <SegButtons
              v-model="form.logs.enabled"
              :options="KEEP"
              label="操作日志保留"
            />
          </SettingRow>
        </AdminCard>
        <AdminCard title="文件类型限制">
          <template #head>
            <SegButtons
              v-model="form.types.rule"
              :options="TYPE_RULES"
              label="限制方式"
            />
          </template>
          <div class="types">
            <el-input
              v-model="form.types.text"
              type="textarea"
              :autosize="{ minRows: 4, maxRows: 10 }"
              :class="{ 'is-bad': checked && problem }"
              aria-label="文件扩展名"
              :placeholder="form.types.rule === 'whitelist' ? '例如 docx, xlsx, pdf' : '例如 exe, bat, msi'"
              spellcheck="false"
            />
            <p :class="{ bad: checked && problem }">
              {{ checked && problem ? problem : `填扩展名，用逗号、空格或换行分开，最多 ${EXTENSIONS_MAX} 个。${form.types.rule === 'whitelist' ? '没有列出的类型都不能上传。' : '留空表示不限制。'}` }}
            </p>
          </div>
        </AdminCard>
      </div>
    </div>
    <SpaceList />
  </AdminPage>
</template>

<style scoped>
.cols { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); align-items: start; gap: 24px; }
.col { min-width: 0; display: flex; flex-direction: column; gap: 24px; }
.empty { min-height: 240px; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; font-size: 13px; color: var(--ink3); }
.tip { min-width: 0; display: flex; align-items: center; gap: 8px; font-size: 12px; line-height: 18px; color: var(--ink3); }
.types { padding: 16px 20px 20px; }
.types p { margin: 8px 0 0; font-size: 12px; line-height: 18px; color: var(--ink3); }
.types p.bad { color: var(--bad-tx); }
.is-bad :deep(.el-textarea__inner) { box-shadow: 0 0 0 1px var(--bad) inset; }
</style>
