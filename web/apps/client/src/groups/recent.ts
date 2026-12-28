import { computed } from 'vue'
import { convEntries } from '../im/session'

/** 选人时的“最近联系人”：单聊的对方，按最近的消息在前。 */
export const recentIds = computed(() => convEntries.value.flatMap((e) => (e.kind === 'conv' && e.conv.type === 'direct' && e.conv.peer_user ? [e.conv.peer_user.id] : [])))
