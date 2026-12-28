/**
 * 开发用假后端的示例数据：账号、部门照 docs/api/stub.md 与 docs/api/http/org.md 的示例，
 * 会话 1024 的最后几条消息照原型「聊天主界面」，方便把界面和原型逐项比对。
 * 只在 VITE_IM_MOCK=1 时被 mock-backend.ts 读取，不参与生产构建。
 */
import type { CardContent, OrgContact, OrgDept, TextContent } from '@im/protocol'

export interface MockUser extends OrgContact {
  password: string
  roles: string[]
}

function u(id: number, name: string, pinyin: string, initials: string, depts: OrgContact['depts'], extra: Partial<MockUser> = {}): MockUser {
  return {
    id,
    username: `IT${String(id).padStart(4, '0')}`,
    display_name: name,
    pinyin,
    pinyin_initials: initials,
    depts,
    password: 'Test1234',
    roles: [],
    ...extra,
  }
}

const m = (dept_id: number, title: string, sort: number, primary = true) => ({ dept_id, title, primary, sort })

export const MOCK_DEPTS: OrgDept[] = [
  { id: 1, parent_id: null as unknown as number, name: '本单位', sort: 0, group_conv_id: 1001 },
  { id: 2, parent_id: 1, name: '综合办公室', sort: 1, leader_ids: [43] },
  { id: 3, parent_id: 1, name: '信息技术部', sort: 2, leader_ids: [12, 21], group_conv_id: 1024 },
  { id: 31, parent_id: 3, name: '网络与安全组', sort: 1 },
  { id: 32, parent_id: 3, name: '运维组', sort: 2 },
  { id: 33, parent_id: 3, name: '应用开发组', sort: 3 },
  { id: 4, parent_id: 1, name: '财务部', sort: 3 },
  { id: 5, parent_id: 1, name: '人事部', sort: 4 },
  { id: 6, parent_id: 1, name: '保卫处', sort: 5 },
]

/**
 * 示例账号（密码都是 Test1234）。第一次用到时才建：模块顶层不留副作用，
 * 生产构建里没有调用方时整份假数据才会被摇掉。
 */
let usersCache: MockUser[] | undefined

export function mockUsers(): MockUser[] {
  if (usersCache) return usersCache
  // 54、55 不在通讯录可见范围内（被隐藏的人）：只在群里能看到姓名
  usersCache = [
    u(9, '王强', 'wangqiang', 'wq', [m(32, '系统管理员', 1)], { phone: '13800001024', extension: '8021', office: '三楼 306', signature: '值班电话 8021，紧急情况直接打', avatar_ver: 2, roles: ['sysadmin'] }),
    u(12, '赵磊', 'zhaolei', 'zl', [m(3, '部门主任', 1)], { extension: '8001', office: '三楼 310', restricted: ['phone'], signature: '周一至周四在三楼 310，周五在机房' }),
    u(21, '李娜', 'lina', 'ln', [m(3, '部门副主任', 2), m(4, '部门副主任', 5, false)], { extension: '8002', office: '三楼 309', restricted: ['phone'], roles: ['dept_admin'] }),
    u(17, '张伟', 'zhangwei', 'zw', [m(31, '网络工程师', 1)], { phone: '13700008812', extension: '8012', office: '三楼 305' }),
    u(15, '陈晨', 'chenchen', 'cc', [m(31, '安全工程师', 2)], { phone: '13500007763', extension: '8015', office: '三楼 305' }),
    u(23, '孙悦', 'sunyue', 'sy', [m(32, '桌面支持', 3)], { extension: '8023', office: '三楼 306' }),
    u(31, '刘洋', 'liuyang', 'ly', [m(33, '开发工程师', 1)], { phone: '13600004410', extension: '8031', office: '三楼 307' }),
    u(32, '周婷', 'zhouting', 'zt', [m(33, '开发工程师', 2)], { extension: '8032', office: '三楼 307' }),
    u(44, '林峰', 'linfeng', 'lf', [m(32, '运维工程师', 4)], { extension: '8024', office: '三楼 306' }),
    u(45, '马骁', 'maxiao', 'mx', [m(31, '网络工程师', 3)], { extension: '8013', office: '三楼 305' }),
    u(46, '高雯', 'gaowen', 'gw', [m(33, '测试工程师', 3)], { extension: '8033', office: '三楼 307' }),
    u(47, '罗斌', 'luobin', 'lb', [m(33, '开发工程师', 4)], { extension: '8034', office: '三楼 307' }),
    u(48, '宋佳', 'songjia', 'sj', [m(3, '文档管理员', 3)], { extension: '8005', office: '三楼 308' }),
    u(49, '许诺', 'xunuo', 'xn', [m(31, '安全审计员', 4)], { extension: '8016', office: '三楼 305' }),
    u(50, '韩冰', 'hanbing', 'hb', [m(33, '前端工程师', 5)], { extension: '8035', office: '三楼 307' }),
    u(51, '曹阳', 'caoyang', 'cy', [m(31, '网络工程师', 5)], { extension: '8017', office: '三楼 305' }),
    u(52, '唐亮', 'tangliang', 'tl', [m(33, '开发工程师', 6)], { extension: '8036', office: '三楼 307' }),
    u(53, '邓超', 'dengchao', 'dc', [m(32, '运维工程师', 5)], { extension: '8025', office: '三楼 306' }),
    u(41, '郑洁', 'zhengjie', 'zj', [m(6, '保卫处干部', 1)], { extension: '6001', office: '一楼 108' }),
    u(42, '吴敏', 'wumin', 'wm', [m(5, '人事专员', 1)], { extension: '5001', office: '二楼 203' }),
    u(43, '何静', 'hejing', 'hj', [m(2, '办公室主任', 1)], { extension: '2001', office: '二楼 201' }),
    u(19, '吴昊', 'wuhao', 'wh', [m(32, '运维工程师', 9)], { disabled: true }),
    u(54, '黄磊', 'huanglei', 'hl', [m(4, '会计', 2)], {}),
    u(55, '梁宇', 'liangyu', 'ly2', [m(4, '出纳', 3)], {}),
  ]
  return usersCache
}

/** 信息技术部的部门群成员（23 人）。 */
export const DEPT_GROUP_MEMBERS = [12, 21, 17, 15, 23, 31, 32, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 41, 42, 43, 9, 54, 55]

export const GROUP_NOTICE = '12 月 21 日起本部门试点新聊天工作台，使用中有问题直接在本群反馈。'

export const TODO_CARD: CardContent = {
  title: '新的群待办：评审降级模式章节',
  status: { text: '待处理', tone: 'warn' },
  fields: [
    { label: '截止', value: '明天 18:00' },
    { label: '负责人', value: '王强' },
    { label: '创建人', value: '李娜' },
  ],
  buttons: [{ text: '查看详情', url: 'https://im.local/todos/1' }],
}

export const APPROVAL_CARD: CardContent = {
  title: '【审批中】你的补卡申请',
  status: { text: '审批中', tone: 'info' },
  fields: [
    { label: '类型', value: '补卡 · 12 月 18 日上午' },
    { label: '审批人', value: '李娜' },
  ],
  buttons: [{ text: '查看详情', url: 'https://im.local/approvals/88' }],
}

const SAMPLE_TEXTS = [
  '收到，我下午看完给意见。',
  '这部分我再补充一下测试用例。',
  '机房今天下午巡检，三楼网络可能闪断几分钟。',
  '文档我已经更新到部门空间了，有空看一下。',
  '好的，周五前我把方案发出来。',
  '这个口径和财务那边确认过了吗？',
  '会议纪要我整理好后发群里。',
  '值班表这周还是按上次的排法。',
  '新同事的账号已经开通了。',
  '打印机的驱动问题已经处理好了。',
]

/** 生成一段日常文字消息（循环使用示例句子）。 */
export function sampleText(index: number): string {
  return SAMPLE_TEXTS[index % SAMPLE_TEXTS.length]!
}

export function textContent(text: string, extra: Partial<TextContent> = {}): TextContent {
  return { text, ...extra }
}
