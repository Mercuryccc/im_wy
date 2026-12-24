import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ContactsTree from '../ContactsTree.vue'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ down: undefined as unknown as { value: boolean }, openAi: vi.fn() }))
vi.mock('../../im/direct', async () => ({ serverDown: (h.down = (await import('vue')).ref(false)) }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return {
    aiAppId: ref(1), book: { childrenOf: () => [], dept: () => undefined }, bookTick: ref(0), convEntries: ref([]), orgReady: ref(false), orgFailed: ref(false),
    openAiEntry: h.openAi, openConversation: vi.fn(), reloadOrg: vi.fn(),
  }
})

beforeEach(() => (h.down.value = false))

describe('通讯录里的 AI 助手', () => {
  it('服务器连不上时写明恢复连接后可用，仍能进去看以前的对话', async () => {
    const w = track(mount(ContactsTree))
    const ai = w.get('.cli.ai')
    expect(ai.text()).toContain('提问、写作、翻译')
    h.down.value = true
    await w.vm.$nextTick()
    expect(ai.text()).toContain('恢复连接后可用')
    expect(ai.text()).not.toContain('提问')
    await ai.trigger('click')
    expect(h.openAi).toHaveBeenCalledOnce()
  })
})
