/** 知识库索引：一个文件的结果怎么写。 */
import type { AIKBJob } from '@im/protocol'
import type { State } from '../ops/nodes'

export const KB_STATES = [
  { value: 'all', label: '全部结果' }, { value: 'done', label: '已入库' }, { value: 'pending', label: '解析中' }, { value: 'failed', label: '失败' }, { value: 'skipped', label: '跳过' },
]
const SKIPS: Record<string, string> = { unsupported: '不支持这种文件', encrypted: '文件有密码', no_text: '抽取不到文字' }

/** 标签后面接着写原因；没说原因的只有标签。 */
export function resultOf({ status, skip_reason, error }: AIKBJob): { state: State; why: string } {
  if (status === 'done') return { state: { kind: 'ok', text: '已入库' }, why: '' }
  if (status === 'pending') return { state: { kind: 'info', text: '解析中' }, why: '' }
  if (status === 'failed') return { state: { kind: 'bad', text: '失败' }, why: error ?? '' }
  return { state: { kind: 'neutral', text: '跳过' }, why: skip_reason ? (SKIPS[skip_reason] ?? skip_reason) : '' }
}
