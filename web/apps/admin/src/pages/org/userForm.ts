/** 人员表单的数据：从人员对象来、只把改过的字段发回去（PATCH 只改出现的字段）。 */
import { ApiError } from '@im/core'
import type { AdminUser, AdminUserUpdateRequest, OrgMembership } from '@im/protocol'
import type { FormItemRule, FormRules } from 'element-plus'
import { fieldErrors } from '../../api/http'
import { merge, type Merged } from '../../api/merge'

export interface UserForm {
  display_name: string
  employee_no: string
  phone: string
  email: string
  joined_on: string
  office: string
  depts: OrgMembership[]
}

/** 各项在抽屉里的名称。 */
export const FIELD_NAMES: Record<keyof UserForm, string> = { display_name: '姓名', employee_no: '工号', phone: '手机号', email: '邮箱', joined_on: '入职日期', office: '办公室', depts: '所属部门、职务和排序' }

export function toForm(u?: AdminUser, deptId?: number): UserForm {
  return {
    display_name: u?.display_name ?? '',
    employee_no: u?.employee_no ?? '',
    phone: u?.phone ?? '',
    email: u?.email ?? '',
    joined_on: u?.joined_on ?? '',
    office: u?.office ?? '',
    depts: u ? u.depts.map((d) => ({ ...d })) : deptId ? [{ dept_id: deptId, title: '', primary: true, sort: 0 }] : [],
  }
}

const trim = (f: UserForm): UserForm => ({
  display_name: f.display_name.trim(),
  employee_no: f.employee_no.trim(),
  phone: f.phone.trim(),
  email: f.email.trim(),
  joined_on: f.joined_on || '',
  office: f.office.trim(),
  depts: f.depts.map((d) => ({ dept_id: d.dept_id, title: (d.title ?? '').trim(), primary: d.primary ?? false, sort: d.sort })),
})

/** 新建时发全部字段，没填的邮箱、入职日期和办公室不发。 */
export function createBody(f: UserForm): UserForm {
  const body: Partial<UserForm> = trim(f)
  if (!body.email) delete body.email
  if (!body.joined_on) delete body.joined_on
  if (!body.office) delete body.office
  return body as UserForm
}

/** 和原来相比改了哪些；没有改动返回 undefined。 */
export function changes(u: AdminUser, f: UserForm): AdminUserUpdateRequest | undefined {
  return rebase(u, f, u).patch
}

/** 资料在编辑期间更新了：没改过的字段用最新的，改过的留着。 */
export const rebase = (old: AdminUser, f: UserForm, latest: AdminUser): Merged<UserForm> => merge(trim(toForm(old)), trim(f), trim(toForm(latest)))

export const mainDept = (f: UserForm): OrgMembership | undefined => f.depts.find((d) => d.primary)

const SORT_MAX = 1000000
const SORT_RANGE = '排序是 1 到 1000000 的整数'
/** 排序框里输入的文字：只留数字，0 和没填一样，由服务端排在该部门最后。 */
export const parseSort = (v: string): number => Number(v.replace(/\D/g, ''))
/** 要传函数：规则随表单数据变的话，Element Plus 会把整张表单重新校验一遍，接口返回的错误就没了。 */
export const sortRule = (row: () => OrgMembership | undefined): FormItemRule => ({ validator: (_r: unknown, _v: unknown, done: (e?: Error) => void) => done((row()?.sort ?? 0) > SORT_MAX ? new Error(SORT_RANGE) : undefined), trigger: 'blur' })

type Check = (rule: unknown, value: unknown, done: (e?: Error) => void) => void
const pattern = (re: RegExp, msg: string): Check => (_rule, value, done) => done(value && !re.test(String(value).trim()) ? new Error(msg) : undefined)

/** 页面先查一遍格式，规则同服务端；是否重复由服务端判断。 */
export function userRules(form: UserForm, builtin: boolean): FormRules {
  const required = (message: string): { required: true; message: string; trigger: 'blur' } => ({ required: true, message, trigger: 'blur' })
  return {
    display_name: [required('请填写姓名')],
    employee_no: builtin ? [] : [required('请填写工号'), { validator: pattern(/^[A-Za-z0-9_-]{1,32}$/, '工号只能用字母、数字、- 和 _，最多 32 个字符'), trigger: 'blur' }],
    phone: [...(builtin ? [] : [required('请填写手机号')]), { validator: pattern(/^\d{11}$/, '手机号是 11 位数字'), trigger: 'blur' }],
    email: [{ validator: pattern(/^[!-?A-~]+@[!-?A-~]+\.[!-?A-~]+$/, '邮箱格式不对'), trigger: 'blur' }],
    title: builtin ? [] : [{ validator: (_r: unknown, _v: unknown, done: (e?: Error) => void) => done(mainDept(form)?.title?.trim() ? undefined : new Error('请填写主部门的职务')), trigger: 'blur' }],
    sort: [sortRule(() => mainDept(form))],
    depts: builtin ? [] : [{ validator: (_r: unknown, _v: unknown, done: (e?: Error) => void) => done(mainDept(form) ? undefined : new Error('至少要有一个部门，并指定主部门')), trigger: 'change' }],
  }
}

/** 保存失败时该显示在哪个字段下面；不是字段的问题返回空对象。 */
export function saveErrors(e: unknown): Record<string, string> {
  if (e instanceof ApiError && e.code === 'username_taken') return { employee_no: '这个工号已有账号或待审核的注册申请' }
  if (e instanceof ApiError && e.code === 'conflict') {
    if (e.details.field === 'phone') return { phone: '手机号和已有人员相同' }
    if (e.details.field === 'email') return { email: '邮箱和已有人员相同' }
  }
  const fields = fieldErrors(e, {
    'phone.invalid': '手机号是 11 位数字',
    'depts.dept_not_found': '有部门已经不存在了，请移除后重选',
    'depts.title_required': '请填写主部门的职务',
    'depts.title_too_long': '职务最多 32 字',
    'depts.primary_count': '请指定一个主部门',
    'depts.sort_out_of_range': SORT_RANGE,
    'office.too_long': '办公室最多 64 字',
  })
  const why = fields.depts ?? ''
  const at = why === SORT_RANGE ? 'sort' : /职务/.test(why) ? 'title' : ''
  return at ? { ...fields, [at]: why, depts: '' } : fields
}
