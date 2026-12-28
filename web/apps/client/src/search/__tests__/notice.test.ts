import { describe, expect, it } from 'vitest'
import type { SearchBucket } from '@im/core'
import { bucketNotice, degradedNotice, filesNotice, idleNotice, noticeHitsNotice } from '../notice'

function bucket(partial: Partial<SearchBucket<unknown>> = {}): SearchBucket<unknown> {
  return {
    status: 'ready',
    items: [],
    total: 0,
    totalCapped: false,
    nextCursor: undefined,
    loadingMore: false,
    moreError: undefined,
    degraded: false,
    scanned: undefined,
    suggest: [],
    error: undefined,
    local: false,
    fallback: undefined,
    ...partial,
  }
}

describe('公告的提示', () => {
  const of = (patch: Partial<SearchBucket<unknown>>, offline = false, byName = false) => noticeHitsNotice(bucket(patch), '评审', offline, byName)

  it('有结果不提示，断开了也照样列；没有结果、结果过多不提会话和发送人', () => {
    expect(of({ items: [{}] })).toBeUndefined()
    expect(of({ items: [{}] }, true)).toBeUndefined()
    expect(of({})).toMatchObject({ kind: 'empty', title: '没有找到公告' })
    expect(of({ status: 'too-broad', suggest: ['conv_id', 'time'] })?.text).toBe('可以缩短时间范围，或者换个更具体的关键词')
  })

  it('没有连上服务器时不管搜到哪一步都说明；其余状态同别的几类', () => {
    expect(of({ status: 'loading' }, true)?.title).toBe('连不上服务器，现在不能搜公告')
    expect(of({ status: 'idle' })?.kind).toBe('loading')
    expect(of({ status: 'rate-limited' })?.title).toBe('搜索过于频繁')
    expect(of({ status: 'failed', error: '服务器开小差了' })?.title).toBe('服务器开小差了')
    expect(of({ items: [{}] }, false, true)?.title).toBe('选了发送人时不搜公告')
  })
})

describe('某一类结果的提示', () => {
  it('有结果就不提示；搜到了但是空的，按类别说', () => {
    expect(bucketNotice(bucket({ items: [{}, {}], total: 2 }), '评审', false, 'messages')).toBeUndefined()
    expect(bucketNotice(bucket(), '评审', false, 'messages')).toEqual({
      kind: 'empty',
      title: '没有找到消息',
      text: '没有找到包含“评审”的消息，换个关键词，或者放宽时间和发送人的限制',
    })
    expect(bucketNotice(bucket(), '评审', false, 'files')?.title).toBe('没有找到聊天文件')
    expect(bucketNotice(bucket(), '评审', false, 'spaces')?.title).toBe('没有找到文件库文件')
  })

  it('搜索中；结果过多时带上服务端建议的筛选', () => {
    expect(bucketNotice(bucket({ status: 'loading' }), '评审', false, 'messages')).toEqual({ kind: 'loading', title: '正在搜索…', text: '' })
    expect(bucketNotice(bucket({ status: 'too-broad', suggest: ['conv_id', 'time'] }), '评审', false, 'messages')).toEqual({
      kind: 'warn',
      title: '结果过多，请缩小范围',
      text: '可以限定会话、缩短时间范围',
    })
    expect(bucketNotice(bucket({ status: 'too-broad' }), '评审', false, 'messages')?.text).toBe('可以限定会话、发送人或时间')
  })

  it('搜索服务不可用：全局搜索时指一条去会话内搜索的路，会话内搜索不多说', () => {
    expect(bucketNotice(bucket({ status: 'unavailable' }), '评审', false, 'messages')).toEqual({
      kind: 'bad',
      title: '搜索服务暂不可用',
      text: '会话内搜索仍然可用：在上方把“会话”限定到一个会话再搜',
      retry: true,
    })
    expect(bucketNotice(bucket({ status: 'unavailable' }), '评审', true, 'messages')).toEqual({
      kind: 'bad',
      title: '搜索服务暂不可用',
      text: '',
      retry: true,
    })
  })

  it('过于频繁、不是会话成员、其他失败', () => {
    expect(bucketNotice(bucket({ status: 'rate-limited' }), '评审', false, 'messages')).toEqual({ kind: 'warn', title: '搜索过于频繁', text: '稍等一下再搜', retry: true })
    expect(bucketNotice(bucket({ status: 'not-member' }), '评审', true, 'messages')).toEqual({
      kind: 'info',
      title: '只能搜索你参与的会话',
      text: '',
    })
    expect(bucketNotice(bucket({ status: 'failed', error: '网络开小差了' }), '评审', false, 'messages')).toEqual({
      kind: 'bad',
      title: '网络开小差了',
      text: '',
      retry: true,
    })
    expect(bucketNotice(bucket({ status: 'failed' }), '评审', false, 'messages')?.title).toBe('搜索没有完成，请稍后再试')
  })

  it('会话内搜索退回了 MySQL：提示只搜了最近 1 万条', () => {
    expect(degradedNotice(bucket({ items: [{}], total: 3, degraded: true }))).toEqual({
      kind: 'info',
      title: '搜索服务暂不可用',
      text: '只搜索了这个会话最近 1 万条消息',
    })
    expect(degradedNotice(bucket({ items: [{}], total: 3 }))).toBeUndefined()
    expect(degradedNotice(bucket({ status: 'loading', degraded: true }))).toBeUndefined()
  })

  it('桌面端服务端搜不了：说明列的只是本机已缓存的记录', () => {
    expect(degradedNotice(bucket({ items: [{}], total: 1, local: true, fallback: 'unavailable' }))).toEqual({
      kind: 'info',
      title: '只显示了本机已缓存的记录',
      text: '搜索服务暂不可用',
    })
    expect(degradedNotice(bucket({ items: [{}], total: 1, local: true }))).toBeUndefined()
  })
})

describe('文件页签的提示', () => {
  it('有一组有结果就不提示，两组各列各的', () => {
    expect(filesNotice(bucket({ items: [{}] }), bucket(), '评审', false)).toBeUndefined()
    expect(filesNotice(bucket(), bucket({ items: [{}] }), '评审', false)).toBeUndefined()
  })

  it('会话内搜索只有聊天文件一组', () => {
    expect(filesNotice(bucket({ status: 'unavailable' }), undefined, '评审', true)?.title).toBe('搜索服务暂不可用')
  })

  it('两组都没有结果：搜索中只说一次，出错的那组优先，都是空的合成一条', () => {
    expect(filesNotice(bucket({ status: 'loading' }), bucket(), '评审', false)?.kind).toBe('loading')
    expect(filesNotice(bucket(), bucket({ status: 'loading' }), '评审', false)?.kind).toBe('loading')
    expect(filesNotice(bucket(), bucket({ status: 'failed', error: '超时' }), '评审', false)?.title).toBe('超时')
    expect(filesNotice(bucket({ status: 'too-broad' }), bucket(), '评审', false)?.title).toBe('结果过多，请缩小范围')
    expect(filesNotice(bucket(), bucket(), '评审', false)).toEqual({
      kind: 'empty',
      title: '没有找到文件',
      text: '没有找到文件名或正文包含“评审”的文件',
    })
  })
})

describe('还没开始搜', () => {
  it('关键词为空：说明搜什么；会话内搜索写明在哪个会话里', () => {
    expect(idleNotice('', false, '信息技术部', 'messages')).toEqual({
      kind: 'empty',
      title: '搜索聊天记录和文件',
      text: '输入关键词，可以按会话、发送人和时间筛选',
    })
    expect(idleNotice('  ', true, '信息技术部', 'files')).toEqual({
      kind: 'empty',
      title: '在“信息技术部”里搜索',
      text: '输入关键词，可以按发送人和时间筛选',
    })
    expect(idleNotice('', false, '信息技术部', 'people')?.title).toBe('搜索联系人和群')
  })

  it('超过 100 个字：提示删短；可以搜时没有提示', () => {
    expect(idleNotice('字'.repeat(101), false, '', 'messages')).toEqual({
      kind: 'warn',
      title: '关键词最多 100 个字',
      text: '现在有 101 个字，删短一些再搜',
    })
    expect(idleNotice('字'.repeat(100), false, '', 'messages')).toBeUndefined()
    expect(idleNotice('  评审  ', false, '', 'messages')).toBeUndefined()
  })
})
