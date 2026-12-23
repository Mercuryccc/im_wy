/** 人员表单的数据：从人员对象来、只把改过的字段发回去（PATCH 只改出现的字段）。 */
import { ApiError } from '@im/core'
import type { AdminUser, AdminUserUpdateRequest, OrgMembership } from '@im/protocol'
import type { FormRules } from 'element-plus'
import { fieldErrors } from '../../api/http'

export interface UserForm {
  display_name: string
  employee_no: string
  phone: string
  email: string
  joined_on: string
  depts: OrgMembership[]
}

export function toForm(u?: AdminUser, deptId?: number): UserForm {
  return {
    display_name: u?.display_name ?? '',
    employee_no: u?.employee_no ?? '',
    phone: u?.phone ?? '',
    email: u?.email ?? '',
    joined_on: u?.joined_on ?? '',
    depts: u ? u.depts.map((d) => ({ ...d })) : deptId ? [{ dept_id: deptId, title: '', primary: true, sort: 0 }] : [],
  }
}

const trim = (f: UserForm): UserForm => ({
  display_name: f.display_name.trim(),
  employee_no: f.employee_no.trim(),
  phone: f.phone.trim(),
  email: f.email.trim(),
  joined_on: f.joined_on || '',
  depts: f.depts.map((d) => ({ dept_id: d.dept_id, title: (d.title ?? '').trim(), primary: d.primary ?? false, sort: d.sort })),
})

/** 新建时发全部字段，没填的邮箱和入职日期不发。 */
export function createBody(f: UserForm): UserForm {
  const body: Partial<UserForm> = trim(f)
  if (!body.email) delete body.email
  if (!body.joined_on) delete body.joined_on
  return body as UserForm
}

/** 和原来相比改了哪些；没有改动返回 undefined。 */
export function changes(u: AdminUser, f: UserForm): AdminUserUpdateRequest | undefined {
  const [before, after] = [trim(toForm(u)), trim(f)]
  const keys = (Object.keys(after) as Array<keyof UserForm>).filter((k) => JSON.stringify(before[k]) !== JSON.stringify(after[k]))
  return keys.length ? Object.fromEntries(keys.map((k) => [k, after[k]])) : undefined
}

/** 换成最新资料时的表单：没改过的字段用最新的，改过的留着。 */
export function rebase(old: AdminUser, f: UserForm, latest: AdminUser): UserForm {
  return { ...toForm(latest), ...(changes(old, f) as Partial<UserForm> | undefined) }
}

/** 两份资料的所属部门是不是一样。 */
export const sameDepts = (a: AdminUser, b: AdminUser): boolean => JSON.stringify(trim(toForm(a)).depts) === JSON.stringify(trim(toForm(b)).depts)

export const mainDept = (f: UserForm): OrgMembership | undefined => f.depts.find((d) => d.primary)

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
  })
  return fields.depts && /职务/.test(fields.depts) ? { ...fields, title: fields.depts, depts: '' } : fields
}
