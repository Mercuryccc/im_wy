import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { track } from '../../test/support'

const h = vi.hoisted(() => ({ download: vi.fn(), preview: vi.fn(), source: vi.fn(), openLink: vi.fn() }))

vi.mock('../../im/transfers', async () => ({
  downloadFile: h.download, isDownloaded: () => false, isInterrupted: () => false, savedPathOf: () => undefined, storedInOf: () => undefined, imageViewerOpen: (await import('vue')).ref(false),
}))
vi.mock('../../im/images', () => ({ imageEntry: () => ({ status: 'ready', url: 'blob:x' }), loadImage: vi.fn(), stickerTooLarge: () => false, localTooLarge: () => false }))
vi.mock('../../im/avatar', () => ({ avatarUrl: () => undefined }))
vi.mock('../../files/space-names', () => ({ needSpaces: () => undefined, spaceName: (_: number, name: string) => name }))
vi.mock('../../preview/state', async () => ({ openPreview: h.preview, openSource: h.source, target: (await import('vue')).shallowRef() }))
vi.mock('../../files/links', () => ({ openLink: h.openLink }))
vi.mock('../../files/SaveDialog.vue', () => ({ default: { template: '<i class="saving" />' } }))
vi.mock('../../desktop/download', () => ({ revealFile: vi.fn() }))

const { default: RecordCard } = await import('../RecordCard.vue')
const { default: RecordDialog } = await import('../RecordDialog.vue')
const { imageViewerOpen } = await import('../../im/transfers')

const item = (sender_name: string, kind: string, content: unknown, more = {}) => ({ sender_kind: 'user', sender_name, kind, content, sent_at: '2026-12-15T02:42:00Z', ...more })
const content = {
  title: '信息技术部的聊天记录',
  items: [
    item('李娜', 'text', { text: '明天十点评审' }),
    item('张伟', 'image', { file: { id: 7, name: '图.png', size: 9 }, width: 30, height: 20 }),
    item('张伟', 'file', { file: { id: 8, name: '方案.docx', size: 2048 } }),
    item('刘洋', 'chat_record', { title: '李娜和张伟的聊天记录' }),
    item('AI 助手', 'markdown', { text: '每天 **400** 元' }, { sender_kind: 'app', ai: {} }),
    item('审批', 'card', { title: '你的加班申请', buttons: [{ text: '查看详情', url: 'https://oa.example.local/1' }] }, { sender_kind: 'app' }),
  ],
}
const conv = { id: 2048, type: 'direct' } as never

beforeEach(() => vi.clearAllMocks())

describe('聊天记录', () => {
  it('AI 生成的内容里外部地址不能点，别人发的照常能点', () => {
    const [md, text] = [{ text: '[原文](https://a.example/x)' }, { text: '见 https://a.example/x' }]
    const items = [item('AI 助手', 'markdown', md, { ai: {} }), item('李娜', 'text', text, { ai: {} }), item('巡检脚本', 'markdown', md, { sender_kind: 'app' }), item('李娜', 'text', text)]
    const w = track(mount(RecordDialog, { props: { title: '', content: { items }, conv }, attachTo: document.body }))
    expect(w.findAll('li').map((e) => e.findAll('.rb a').length)).toEqual([0, 0, 1, 1])
    expect(w.findAll('.tx').map((e) => e.text())).toEqual(['原文（https://a.example/x）', '见 https://a.example/x', '原文', '见 https://a.example/x'])
  })

  it('卡片：标题、前几条和总条数；点一下打开', async () => {
    const w = track(mount(RecordCard, { props: { record: { title: content.title, lines: ['李娜：明天十点评审', '张伟：[图片]'], total: 5 } } }))
    expect(w.get('b').text()).toBe('信息技术部的聊天记录')
    expect(w.findAll('.rls > span').map((l) => l.text())).toEqual(['李娜：明天十点评审', '张伟：[图片]'])
    expect(w.text()).toContain('聊天记录 · 5 条')
    await w.trigger('click')
    expect(w.emitted('open')).toHaveLength(1)
  })

  it('打开后按顺序显示全部条目和原发送者；嵌套的只有标题、没有可点的地方', () => {
    const w = track(mount(RecordDialog, { props: { title: content.title, content, conv }, attachTo: document.body }))
    const rows = w.findAll('li')
    expect(rows.map((r) => r.get('.who b').text())).toEqual(['李娜', '张伟', '张伟', '刘洋', 'AI 助手', '审批'])
    expect(rows[0]!.get('.tx').text()).toBe('明天十点评审')
    expect(rows[3]!.get('.tx').text()).toBe('[聊天记录] 李娜和张伟的聊天记录')
    expect(rows[3]!.find('button').exists()).toBe(false)
    expect(rows[4]!.text()).toContain('由 AI 生成，仅供参考')
    expect(rows[4]!.get('strong').text()).toBe('400')
    expect(rows[5]!.get('.acf').text()).toContain('来自 审批')
  })

  it('问文件库的回答：出处能点开', async () => {
    const source = { no: 1, file_id: 5601, file_name: '差旅费管理办法.pdf', space_id: 1, space_name: '本单位空间', page: 3, snippet: '' }
    const w = track(mount(RecordDialog, { props: { title: '', content: { items: [item('AI 助手', 'markdown', { text: '按标准[1]' }, { ai: { sources: [source] } })] }, conv }, attachTo: document.body }))
    await w.get('.md .cno').trigger('click')
    await w.get('.cite').trigger('click')
    expect(h.source.mock.calls).toEqual([[source], [source]])
  })

  it('文件能预览、下载、存入文件库；图片能看大图，Esc 先关大图再关聊天记录', async () => {
    const w = track(mount(RecordDialog, { props: { title: content.title, content, conv }, attachTo: document.body }))
    const file = w.findAll('li')[2]!
    const press = (text: string) => file.findAll('button').find((b) => b.text() === text)!.trigger('click')
    await press('下载')
    expect(h.download).toHaveBeenCalledWith(expect.objectContaining({ id: 8, name: '方案.docx' }))
    await press('预览')
    expect(h.preview).toHaveBeenCalledWith({ file: expect.objectContaining({ id: 8 }), info: content.title })

    await w.findAll('li')[1]!.get('button').trigger('click')
    expect(document.querySelector('.iv')).not.toBeNull()
    expect(imageViewerOpen.value).toBe(true) // 传输列表被盖住了
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await w.vm.$nextTick()
    expect(document.querySelector('.iv')).toBeNull()
    expect(imageViewerOpen.value).toBe(false)
    expect(w.emitted('close')).toBeUndefined()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(w.emitted('close')).toHaveLength(1)
  })
})
