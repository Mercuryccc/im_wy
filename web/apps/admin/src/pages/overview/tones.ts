/** 告警和最近事件的严重程度。 */
import type { State } from '../ops/nodes'

export const TONES: Record<string, State> = {
  ok: { kind: 'ok', text: '正常' },
  info: { kind: 'neutral', text: '提示' },
  warn: { kind: 'warn', text: '注意' },
  bad: { kind: 'bad', text: '异常' },
}
