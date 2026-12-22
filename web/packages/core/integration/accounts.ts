/**
 * 联调测试的账号和部门：全部是虚构的，由测试直接写进临时数据库（服务端没有建账号的入口，也不留默认账号）。
 * 口令每次运行随机生成，不写进代码和日志。
 */
import * as crypto from 'node:crypto'

export interface TestAccount {
  id: number
  username: string
  name: string
  /** 姓名全拼，写法同 server/internal/org 的 Pinyin。 */
  pinyin: string
  dept: number
  title: string
  status?: 'disabled'
  /** 首次登录必须改密。 */
  mustChange?: boolean
  sysadmin?: boolean
}

export const DEPTS = {
  root: { id: 1, parent: null, name: '联调测试单位', path: '/1/' },
  one: { id: 2, parent: 1, name: '测试一部', path: '/1/2/' },
  two: { id: 3, parent: 1, name: '测试二部', path: '/1/3/' },
} as const

export const ACCOUNTS = {
  /** 收发、文件用例的主要三人。 */
  jia: { id: 101, username: 'TEST001', name: '测试甲', pinyin: 'ceshijia', dept: 2, title: '测试主管', sysadmin: true },
  yi: { id: 102, username: 'TEST002', name: '测试乙', pinyin: 'ceshiyi', dept: 2, title: '测试员' },
  bing: { id: 103, username: 'TEST003', name: '测试丙', pinyin: 'ceshibing', dept: 3, title: '测试员' },
  /** 只用来输错密码（会被锁定）。 */
  locked: { id: 104, username: 'TEST004', name: '测试丁', pinyin: 'ceshiding', dept: 3, title: '测试员' },
  /** 已停用。 */
  left: { id: 105, username: 'TEST005', name: '测试戊', pinyin: 'ceshiwu', dept: 3, title: '测试员', status: 'disabled' },
  /** 首次登录必须改密。 */
  fresh: { id: 106, username: 'TEST006', name: '测试己', pinyin: 'ceshiji', dept: 2, title: '测试员', mustChange: true },
} as const satisfies Record<string, TestAccount>

export type AccountKey = keyof typeof ACCOUNTS

/** 随机口令，满足默认密码规则（8 位以上、有大小写和数字）。 */
export function randomPassword(): string {
  return `Aa1${crypto.randomBytes(12).toString('hex')}`
}

type Argon2Sync = (
  algorithm: 'argon2id',
  p: { message: string; nonce: Buffer; parallelism: number; tagLength: number; memory: number; passes: number },
) => Buffer

/** Argon2id 的 PHC 字符串，与 server/internal/auth/password.go 的格式相同。用较小的内存参数，服务端按串里的参数校验。 */
export function hashPassword(password: string): string {
  // Node 24.7 起自带 argon2；@types/node 22 里还没有它的类型
  const { argon2Sync } = crypto as unknown as { argon2Sync?: Argon2Sync }
  if (!argon2Sync) throw new Error('联调测试需要 Node 24.7 以上（自带 argon2）')
  const salt = crypto.randomBytes(16)
  const [memory, passes, parallelism] = [19456, 2, 1]
  const key = argon2Sync('argon2id', { message: password, nonce: salt, parallelism, tagLength: 32, memory, passes })
  const b64 = (b: Buffer): string => b.toString('base64').replace(/=+$/, '')
  return `$argon2id$v=19$m=${memory},t=${passes},p=${parallelism}$${b64(salt)}$${b64(key)}`
}

/** 建部门和账号的 SQL。值都来自上面的常量和哈希，没有需要转义的字符。 */
export function seedSQL(password: string): string {
  const now = 'UTC_TIMESTAMP(3)'
  const lines = ['INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1);']
  for (const d of Object.values(DEPTS)) {
    lines.push(
      `INSERT INTO departments (id, parent_id, name, path, sort, source, org_seq, created_at, updated_at)
       VALUES (${d.id}, ${d.parent ?? 'NULL'}, '${d.name}', '${d.path}', ${d.id}, 'manual', 1, ${now}, ${now});`,
    )
  }
  for (const a of Object.values(ACCOUNTS) as TestAccount[]) {
    lines.push(
      `INSERT INTO users (id, username, display_name, pinyin, employee_no, extension, password_hash, status, source, must_change_password, org_seq, created_at, updated_at)
       VALUES (${a.id}, '${a.username}', '${a.name}', '${a.pinyin}', '${a.username}', '${a.id}', '${hashPassword(password)}', '${a.status ?? 'active'}', 'manual', ${a.mustChange ?? false}, 1, ${now}, ${now});`,
      `INSERT INTO user_departments (user_id, dept_id, title, is_primary, sort, org_seq) VALUES (${a.id}, ${a.dept}, '${a.title}', TRUE, ${a.id}, 1);`,
    )
    if (a.sysadmin) lines.push(`INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (${a.id}, 'sysadmin', 0, ${now});`)
  }
  return lines.join('\n')
}
