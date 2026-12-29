import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { DownloadSnapshot, MessageFile, UploadSnapshot } from '@im/core'
import FileCard from '../FileCard.vue'
import TransferPanel from '../TransferPanel.vue'
import UploadCard from '../UploadCard.vue'
import type { DownloadRecord } from '../../im/transfers'
import { track } from '../../test/support'

const MB = 1024 * 1024

function snap(over: Partial<UploadSnapshot> = {}): UploadSnapshot {
  return {
    id: 't1',
    name: '设备镜像-v2.iso',
    size: 100 * MB,
    target: { purpose: 'chat', conv_id: 2048 },
    phase: 'uploading',
    hashed: 100 * MB,
    sent: 58 * MB,
    speed: 46 * MB,
    eta: 30,
    instant: false,
    resumedFrom: 0,
    meta: { convId: 2048, kind: 'file' },
    createdAt: Date.parse('2026-12-21T01:00:00Z'),
    ...over,
  }
}

function buttons(wrapper: { findAll: (s: string) => Array<{ text: () => string }> }): string[] {
  return wrapper.findAll('button').map((b) => b.text().trim())
}

describe('上传卡片', () => {
  it('上传中：进度条、已传 / 总大小、速度和剩余时间；暂停、取消发出事件', async () => {
    const wrapper = track(mount(UploadCard, { props: { snap: snap() } }))
    expect(wrapper.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('58')
    expect(wrapper.get('.pc').text()).toBe('58 MB / 100 MB')
    expect(wrapper.get('[role="status"]').text()).toBe('58% · 46 MB/s · 约剩 30 秒')
    expect(buttons(wrapper)).toEqual(['暂停', '取消'])
    await wrapper.findAll('button')[0]!.trigger('click')
    await wrapper.findAll('button')[1]!.trigger('click')
    expect(wrapper.emitted('pause')).toEqual([['t1']])
    expect(wrapper.emitted('cancel')).toEqual([['t1']])
  })

  it('网络中断：警示色文字和“继续上传”；已暂停：“继续”', async () => {
    const wrapper = track(mount(UploadCard, { props: { snap: snap({ phase: 'interrupted', speed: 0, eta: undefined, sent: 37 * MB }) } }))
    expect(wrapper.get('.xff .wn').text()).toBe('网络中断，已暂停在 37%')
    expect(wrapper.get('.prog').classes()).toContain('s-warn')
    expect(buttons(wrapper)).toEqual(['继续上传', '取消'])
    await wrapper.findAll('button')[0]!.trigger('click')
    expect(wrapper.emitted('resume')).toEqual([['t1']])

    await wrapper.setProps({ snap: snap({ phase: 'paused', speed: 0, eta: undefined }) })
    expect(wrapper.get('[role="status"]').text()).toBe('已暂停 · 58%')
    expect(buttons(wrapper)).toEqual(['继续', '取消'])
  })

  it('服务器校验中不能取消', () => {
    const wrapper = track(mount(UploadCard, { props: { snap: snap({ phase: 'completing', sent: 100 * MB }) } }))
    expect(wrapper.get('[role="status"]').text()).toBe('服务器正在校验文件…')
    expect(buttons(wrapper)).toEqual([])
  })
})

describe('文件消息卡片', () => {
  const file: MessageFile = { kind: 'file', id: 502, name: 'V1 技术设计.docx', size: 2.4 * MB }
  const base = { file, mine: false, instant: false, downloaded: false, sending: false }

  it('收到的：未下载 · 预览 · 下载 · 存入文件库，点了发出对应事件', async () => {
    const wrapper = track(mount(FileCard, { props: base }))
    expect(wrapper.get('.fm b').text()).toBe('V1 技术设计.docx')
    expect(wrapper.get('.fm .num').text()).toBe('2.4 MB')
    expect(wrapper.get('.xff').text()).toContain('未下载')
    expect(buttons(wrapper)).toEqual(['预览', '下载', '存入文件库'])
    const [preview, download, store] = wrapper.findAll('button')
    await preview!.trigger('click')
    await download!.trigger('click')
    await store!.trigger('click')
    expect(wrapper.emitted('preview')).toHaveLength(1)
    expect(wrapper.emitted('download')).toHaveLength(1)
    expect(wrapper.emitted('store')).toHaveLength(1)
  })

  it('点过下载显示“已开始下载”；本人秒传发出的只显示秒传完成，没有操作', async () => {
    const wrapper = track(mount(FileCard, { props: { ...base, downloaded: true } }))
    expect(wrapper.get('.xff .ok').text()).toBe('已开始下载')
    // 桌面端断开了：不能打着勾说已开始
    await wrapper.setProps({ interrupted: true })
    expect(wrapper.get('.xff').text()).toContain('下载已中断')
    expect(wrapper.find('.xff .ok').exists()).toBe(false)
    await wrapper.setProps({ mine: true, instant: true, downloaded: false, interrupted: false })
    expect(wrapper.get('.xff .ok').text()).toBe('秒传完成（服务器已有相同文件）')
    expect(buttons(wrapper)).toEqual([])
  })

  it('服务端不给存档的直连文件：写明不能接收，没有按钮', () => {
    const wrapper = track(mount(FileCard, { props: { ...base, file: { ...base.file, id: 0 }, direct: { canReceive: false, refused: true } } }))
    expect([wrapper.get('.xff').text(), buttons(wrapper)]).toEqual(['服务器没有存档，不能接收', []])
  })

  it('粘贴后直连发出的文件加密存在本机：不给“打开所在文件夹”', async () => {
    const wrapper = track(mount(FileCard, { props: { ...base, file: { ...base.file, id: 0 }, mine: true, direct: { path: 'D:/方案.docx', canReceive: false } } }))
    expect(buttons(wrapper)).toEqual(['打开所在文件夹'])
    await wrapper.setProps({ direct: { path: 'C:/direct/1.docx', sealed: true, canReceive: false } })
    expect(buttons(wrapper)).toEqual([])
    expect(wrapper.get('.xff').text()).toBe('从本机直连发送')
  })

  it('桌面端下载到本机后：已下载到本机 · 打开所在文件夹 · 存入文件库（原型 FileTransfer）', async () => {
    const wrapper = track(mount(FileCard, { props: { ...base, downloaded: true, saved: true } }))
    expect(wrapper.get('.xff .ok').text()).toBe('已下载到本机')
    expect(buttons(wrapper)).toEqual(['打开所在文件夹', '存入文件库'])
    await wrapper.findAll('button')[0]!.trigger('click')
    expect(wrapper.emitted('reveal')).toHaveLength(1)
  })

  it('刚存进文件库的写明存到哪里，还可以再存到别处', () => {
    const wrapper = track(mount(FileCard, { props: { ...base, stored: '信息技术部空间' } }))
    expect(wrapper.get('.fm .num').text()).toBe('2.4 MB · 已存入信息技术部空间')
    expect(buttons(wrapper)).toContain('存入文件库')
  })

  it('还没上传的文件（ID 为 0）不能下载；发送中的按钮不可点', async () => {
    const wrapper = track(mount(FileCard, { props: { ...base, mine: true, file: { ...file, id: 0 } } }))
    expect(wrapper.get('.xff').text()).toContain('文件还没有上传')
    expect(buttons(wrapper)).toEqual([])
    await wrapper.setProps({ file, sending: true })
    expect(wrapper.findAll('button')).toHaveLength(3)
    expect(wrapper.findAll('button').every((b) => (b.element as HTMLButtonElement).disabled)).toBe(true)
  })
})

describe('传输列表', () => {
  const downloads: DownloadRecord[] = [{ key: 'd1', fileId: 502, name: 'V1 技术设计.docx', size: 2.4 * MB, at: Date.parse('2026-12-21T01:30:00Z') }]

  it('进行中和已完成分组，已完成按时间从近到远；点进行中的一项打开它所在的会话', async () => {
    const uploads = [
      snap(),
      snap({ id: 't2', name: '巡检记录.xlsx', size: 2 * MB, sent: 2 * MB, phase: 'done', finishedAt: Date.parse('2026-12-21T01:10:00Z') }),
      snap({ id: 't3', name: '被取消的.zip', phase: 'canceled' }),
    ]
    const wrapper = track(mount(TransferPanel, { props: { uploads, downloads } }))
    const sections = wrapper.findAll('section')
    expect(sections[0]!.get('.lb').text()).toBe('进行中1')
    expect(sections[0]!.get('.tq b').text()).toBe('设备镜像-v2.iso')
    expect(sections[0]!.get('.tq small').text()).toBe('58% · 46 MB/s')
    expect(sections[1]!.get('.lb').text()).toBe('已完成2')
    expect(sections[1]!.findAll('.tq b').map((b) => b.text())).toEqual(['V1 技术设计.docx', '巡检记录.xlsx'])
    expect(wrapper.text()).not.toContain('被取消的.zip')

    await sections[0]!.get('button.tq').trigger('click')
    expect(wrapper.emitted('open')).toEqual([[2048]])
    await wrapper.get('button[aria-label="收起传输列表"]').trigger('click')
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('桌面端的下载：进行中显示进度，断开后能继续、能取消，下完显示“已接收”', async () => {
    const job = (over: Partial<DownloadSnapshot>): DownloadRecord[] => [
      { ...downloads[0]!, job: { id: 'd1', fileId: 502, name: 'V1 技术设计.docx', path: 'D:\\a.docx', size: 100 * MB, received: 58 * MB, speed: 46 * MB, phase: 'running', createdAt: 0, ...over } },
    ]
    const wrapper = track(mount(TransferPanel, { props: { uploads: [], downloads: job({}) } }))
    expect(wrapper.get('.lb').text()).toBe('进行中1')
    expect(wrapper.get('.tq small').text()).toBe('58% · 46 MB/s')
    expect(wrapper.get('.prog i').attributes('style')).toContain('58%')
    expect(buttons(wrapper).slice(1)).toEqual(['取消'])

    await wrapper.setProps({ downloads: job({ phase: 'interrupted' }) })
    expect(wrapper.get('.tq small').text()).toBe('网络中断，已暂停在 58%')
    await wrapper.get('button[aria-label="继续下载 V1 技术设计.docx"]').trigger('click')
    await wrapper.get('button[aria-label="取消下载 V1 技术设计.docx"]').trigger('click')
    expect([wrapper.emitted('resume'), wrapper.emitted('cancel'), wrapper.emitted('open')]).toEqual([[['d1']], [['d1']], undefined])

    await wrapper.setProps({ downloads: job({ phase: 'failed', error: new TypeError('x') }) })
    expect(wrapper.get('.tq small').text()).toBe('网络连接失败，请稍后重试')
    expect(buttons(wrapper).slice(1)).toEqual(['重试', '取消'])

    await wrapper.setProps({ downloads: job({ phase: 'done', finishedAt: downloads[0]!.at }) })
    expect(wrapper.get('.lb').text()).toBe('已完成1')
    expect(wrapper.get('.tq small').text()).toMatch(/^已接收 · 100 MB · \d\d:\d\d$/)
    expect(buttons(wrapper)).toHaveLength(1)
  })

  it('桌面端说明没下完就退出的怎么接着下；浏览器端没有这一条', () => {
    const tips = () => track(mount(TransferPanel, { props: { uploads: [], downloads: [] } })).get('.tips').text()
    expect(tips()).not.toContain('退出程序')
    vi.stubGlobal('__TAURI_INTERNALS__', {})
    expect(tips()).toContain('没下完就退出程序的下载，重新点下载、选原来的位置，会接着下。')
    vi.unstubAllGlobals()
  })

  it('网络中断的项文字用警示色；没有记录时给出说明', async () => {
    const wrapper = track(mount(TransferPanel, { props: { uploads: [snap({ phase: 'interrupted', speed: 0, eta: undefined })], downloads: [] } }))
    expect(wrapper.get('.tq small').classes()).toContain('tx-warn')
    await wrapper.setProps({ uploads: [], downloads: [] })
    expect(wrapper.get('.empty').text()).toContain('还没有传输记录')
  })
})
