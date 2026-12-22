/**
 * 写公告（notices.md「草稿」「POST notices」）：标题、正文、附件、范围、提醒方式，存草稿和发布。
 *
 * 没保存就离开发布页的内容留在内存里（按草稿分开），回来接着写；刷新页面或退出登录就没有了。
 */
import { computed, ref, watch } from 'vue'
import { ApiError, blobSource, noticeErrorText, uploadView, uuid7 } from '@im/core'
import type { DeptRef, NoticeDraft, NoticeDraftSaveRequest, NoticeScope, UserRef } from '@im/protocol'
import { im } from '../client'
import { toast } from '../im/notify'
import { meId } from '../im/session'
import { cancelUpload, uploadSnapshots, uploads } from '../im/transfers'
import { hasText } from './body'
import { go, route } from './route'
import { composeOptions } from './state'

export const TITLE_MAX = 60
export const BODY_MAX = 100_000
export const FILES_MAX = 10
export const DEPTS_MAX = 100
export const USERS_MAX = 500

export interface ComposeFile {
  name: string
  mime?: string
  size: number
  /** 已经传好的文件；正在上传时没有。 */
  fileId?: number
  /** 上传任务。 */
  uploadId?: string
  /** 从文件库选的：所在位置。 */
  source?: string
}

export interface ComposeForm {
  /** 草稿 ID；还没存过草稿时为 0。 */
  draftId: number
  title: string
  body: string
  important: boolean
  kind: 'all' | 'depts' | 'users'
  depts: DeptRef[]
  users: UserRef[]
  publishDeptId: number
  files: ComposeFile[]
  /** 重复提交只发布一次。 */
  requestId: string
  /** 最后一次保存的内容，用来判断有没有改过。 */
  saved: string
  savedAt: string
}

/** 换一份草稿时换成另一个对象，编辑框据此重建。 */
export const form = ref<ComposeForm>()
export const status = ref<'loading' | 'ready' | 'failed'>('loading')
export const loadError = ref('')
export const busy = ref<'' | 'save' | 'publish'>('')
/** 接收人数；还没选范围或正在算时为 undefined。 */
export const recipientCount = ref<number>()

const kept = new Map<number, ComposeForm>()
let token = 0

const signature = (f: ComposeForm): string => JSON.stringify([f.title, f.body, f.important, scopeOf(f) ?? f.kind, f.publishDeptId, f.files.map((x) => x.fileId ?? x.uploadId)])
export const dirty = computed(() => !!form.value && signature(form.value) !== form.value.saved)

/** 范围；部门或人员还一个没选时没有。 */
export function scopeOf(f: Pick<ComposeForm, 'kind' | 'depts' | 'users'>): NoticeScope | undefined {
  if (f.kind === 'all') return { kind: 'all' }
  if (f.kind === 'depts') return f.depts.length ? { kind: 'depts', dept_ids: f.depts.map((d) => d.id) } : undefined
  return f.users.length ? { kind: 'users', user_ids: f.users.map((u) => u.id) } : undefined
}

function blank(): ComposeForm {
  const options = composeOptions.value
  return withSaved({
    draftId: 0,
    title: '',
    body: '',
    important: false,
    kind: options?.can_publish_all ? 'all' : 'depts',
    depts: [],
    users: [],
    publishDeptId: options?.default_publish_dept?.id ?? 0,
    files: [],
    requestId: uuid7(),
    saved: '',
    savedAt: '',
  })
}

function withSaved(f: ComposeForm): ComposeForm {
  f.saved = signature(f)
  return f
}

function fromDraft(d: NoticeDraft): ComposeForm {
  const base = blank()
  const kind = d.scope?.kind
  return withSaved({
    ...base,
    draftId: d.id,
    title: d.title,
    body: d.body_html,
    important: d.important,
    kind: kind === 'all' || kind === 'depts' || kind === 'users' ? kind : base.kind,
    depts: d.scope?.depts ?? [],
    users: d.scope?.users ?? [],
    publishDeptId: d.publish_dept?.id ?? base.publishDeptId,
    files: filesOf(d),
    savedAt: d.updated_at,
  })
}

const filesOf = (d: NoticeDraft): ComposeFile[] =>
  d.attachments.map((a) => ({ name: a.file.name ?? '附件', mime: a.file.mime, size: a.file.size ?? 0, fileId: a.file.id, source: a.source }))

/** 打开发布页：有没保存的内容就接着写，草稿从服务端取。 */
export async function open(draftId: number): Promise<void> {
  const mine = ++token
  const current = form.value
  if (current && current.draftId === draftId && status.value === 'ready') return
  stash()
  const old = kept.get(draftId)
  if (old || !draftId) {
    kept.delete(draftId)
    form.value = old ?? blank()
    status.value = 'ready'
    return
  }
  form.value = undefined
  status.value = 'loading'
  try {
    const draft = await im.notices.draft(draftId)
    if (mine !== token) return
    form.value = fromDraft(draft)
    status.value = 'ready'
  } catch (e) {
    if (mine !== token) return
    status.value = 'failed'
    loadError.value = e instanceof ApiError && e.code === 'not_found' ? '这份草稿已经发布或删除' : noticeErrorText(e, '草稿没有取到')
  }
}

/** 离开发布页：改过的留着，没改过的丢掉。 */
export function stash(): void {
  if (form.value && dirty.value) kept.set(form.value.draftId, form.value)
  form.value = undefined
}

/** 草稿删掉了：内存里留着的也丢掉。 */
export function dropDraft(draftId: number): void {
  kept.delete(draftId)
}

// ---- 附件 ----

export async function addFiles(files: File[]): Promise<void> {
  const f = form.value
  if (!f) return
  for (const file of files) {
    if (f.files.length >= FILES_MAX) return toast(`附件最多 ${FILES_MAX} 个`, 'warn')
    const problem = await uploads.check(file)
    if (problem) {
      toast(`${file.name}：${problem}`, 'warn', 4000)
      continue
    }
    const task = uploads.add(blobSource(file, file.name), { purpose: 'notice' }, { notice: true })
    f.files.push({ name: file.name, mime: file.type, size: file.size, uploadId: task.id })
  }
}

export function addLibraryFile(file: ComposeFile): string | undefined {
  const f = form.value
  if (!f) return undefined
  if (f.files.some((x) => x.fileId === file.fileId)) return '这个文件已经添加过了'
  if (f.files.length >= FILES_MAX) return `附件最多 ${FILES_MAX} 个`
  f.files.push(file)
  return undefined
}

export function removeFile(index: number): void {
  const [file] = form.value?.files.splice(index, 1) ?? []
  if (file?.uploadId && !file.fileId) cancelUpload(file.uploadId)
}

/** 附件的状态说明；正在上传的显示进度。 */
export function fileState(file: ComposeFile): { text: string; bad: boolean; retry: boolean } {
  if (file.fileId) return { text: file.source ?? '已上传', bad: false, retry: false }
  const s = uploadSnapshots.value.find((x) => x.id === file.uploadId)
  if (!s) return { text: '没有上传成功', bad: true, retry: false }
  const v = uploadView(s)
  return { text: v.text, bad: s.phase === 'failed', retry: v.action === 'resume' }
}

uploads.onChange((s) => {
  if (s.phase !== 'done' || !s.meta?.notice || !s.file) return
  for (const f of [form.value, ...kept.values()]) {
    const file = f?.files.find((x) => x.uploadId === s.id)
    if (file) file.fileId = s.file.id
  }
})

// ---- 检查、保存、发布 ----

/** 发布前还差什么；可以发布时为空。 */
export function missing(f: ComposeForm): string {
  if (!f.title.trim()) return '还没有写标题'
  if (!hasText(f.body)) return '还没有写正文'
  if (f.body.length > BODY_MAX) return '正文太长，请精简后再发布'
  if (!scopeOf(f)) return f.kind === 'depts' ? '还没有选部门' : '还没有选人员'
  if (f.files.some((x) => !x.fileId)) return '附件还没有上传完'
  return ''
}

function draftRequest(f: ComposeForm): NoticeDraftSaveRequest {
  return {
    title: f.title.trim(),
    body_html: f.body,
    important: f.important,
    scope: scopeOf(f),
    publish_dept_id: f.publishDeptId || undefined,
    attachment_file_ids: f.files.flatMap((x) => x.fileId ?? []),
  }
}

/** 出错的原因；范围里有超出权限的，点出是哪几个。 */
function problemText(e: unknown, f: ComposeForm, fallback: string): string {
  if (e instanceof ApiError && e.code === 'notice_scope_not_allowed') {
    const has = (key: string, id: number) => Array.isArray(e.details[key]) && (e.details[key] as unknown[]).includes(id)
    const names = [...f.depts.filter((d) => has('dept_ids', d.id)).map((d) => d.name), ...f.users.filter((u) => has('user_ids', u.id)).map((u) => u.display_name)]
    if (names.length) return `你不能向${names.join('、')}发布，请移除后再试`
  }
  if (e instanceof ApiError && e.code === 'conflict') return `草稿最多 ${String(e.details.limit ?? 20)} 份，请先删掉不用的`
  if (e instanceof ApiError && e.code === 'not_found') return '草稿、附件或范围里的部门、人员已经不在了，请检查后再试'
  return noticeErrorText(e, fallback)
}

/** 存草稿；返回没存成的原因。 */
export async function saveDraft(): Promise<string | undefined> {
  const f = form.value
  if (!f || busy.value) return undefined
  busy.value = 'save'
  const sent = signature(f)
  try {
    const req = draftRequest(f)
    const uploading = f.files.filter((x) => !x.fileId)
    const draft = f.draftId ? await im.notices.saveDraft(f.draftId, req) : await im.notices.createDraft(req)
    const isNew = !f.draftId
    f.draftId = draft.id
    f.savedAt = draft.updated_at
    // 从文件库选的，存草稿后换成公告自己的文件 ID；保存期间又改过的，留着现在的内容
    if (signature(f) === sent) {
      f.files = [...filesOf(draft), ...uploading]
      f.saved = uploading.length ? '' : signature(f)
    }
    if (isNew && form.value === f) go({ at: 'compose', draftId: draft.id })
    toast(uploading.length ? '草稿已保存，没传完的附件不在里面' : '草稿已保存', uploading.length ? 'warn' : 'ok')
    return undefined
  } catch (e) {
    // 草稿在别处发布或删除了：内容还在，下次存成新的草稿
    if (e instanceof ApiError && e.code === 'not_found' && f.draftId && !(await exists(f.draftId))) {
      f.draftId = 0
      if (form.value === f) go({ at: 'compose', draftId: 0 })
      return '这份草稿已经在别处发布或删除；要留下现在的内容，请再点一次“存草稿”'
    }
    return problemText(e, f, '草稿没有保存，请重试')
  } finally {
    busy.value = ''
  }
}

async function exists(draftId: number): Promise<boolean> {
  try {
    await im.notices.draft(draftId)
    return true
  } catch (e) {
    return !(e instanceof ApiError && e.code === 'not_found')
  }
}

/** 发布；成功后到公告详情。 */
export async function publish(): Promise<string | undefined> {
  const f = form.value
  if (!f || busy.value) return undefined
  const lack = missing(f)
  if (lack) return lack
  busy.value = 'publish'
  try {
    const notice = await im.notices.publish({
      title: f.title.trim(),
      body_html: f.body,
      important: f.important,
      scope: scopeOf(f)!,
      publish_dept_id: f.publishDeptId || undefined,
      attachment_file_ids: f.files.flatMap((x) => x.fileId ?? []),
      draft_id: f.draftId || undefined,
      request_id: f.requestId,
    })
    kept.delete(f.draftId)
    if (form.value === f) {
      form.value = undefined
      go({ at: 'detail', id: notice.id })
    }
    toast(`公告已发布，${notice.recipient_count} 人会收到`, 'ok')
    return undefined
  } catch (e) {
    if (e instanceof ApiError && e.code === 'not_found' && f.draftId && !(await exists(f.draftId)))
      return '这份草稿已经在别处发布或删除，没有重复发布。请先到“我发布的”里看一下'
    return problemText(e, f, '没有发布成功，请重试')
  } finally {
    busy.value = ''
  }
}

// ---- 接收人数 ----

let countToken = 0
let timer: ReturnType<typeof setTimeout> | undefined
watch(
  () => (form.value ? JSON.stringify(scopeOf(form.value) ?? null) : ''),
  (key) => {
    const mine = ++countToken
    clearTimeout(timer)
    recipientCount.value = undefined
    const scope = key ? (JSON.parse(key) as NoticeScope | null) : null
    if (!scope) return
    if (scope.kind === 'all') {
      recipientCount.value = composeOptions.value?.all_user_count
      return
    }
    timer = setTimeout(async () => {
      try {
        const res = await im.notices.scopeCount(scope)
        if (mine === countToken) recipientCount.value = res.recipient_count
      } catch {
        /* 算不出来时不显示；发布时服务端会再检查 */
      }
    }, 300)
  },
)

watch([() => (route.value.at === 'compose' ? route.value.draftId : -1), () => !!composeOptions.value, meId], ([draftId, allowed, me]) => {
  if (!me) {
    kept.clear()
    form.value = undefined
  } else if (draftId < 0) stash()
  else if (allowed) void open(draftId)
}, { immediate: true })
