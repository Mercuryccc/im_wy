import { mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import type { ImageEntry } from '../../im/images'

const h = vi.hoisted(() => ({ entries: {} as Record<number, unknown> }))
vi.mock('../../client', () => ({ im: {} }))
vi.mock('../../im/images', async (original) => ({ ...(await original<object>()), imageEntry: (_: string, id: number) => h.entries[id], loadImage: vi.fn() }))
const { default: StickerThumb } = await import('../StickerThumb.vue')
const { default: ImageCard } = await import('../ImageCard.vue')

const ready = (width?: number, height = width): ImageEntry => ({ status: 'ready', url: 'blob:x', ...(width && height ? { size: { width, height } } : {}) })

it('表情消息：边长太大、读不出宽高的先占位，点了才放进页面；换了一个重新看', async () => {
  h.entries = { 1: ready(240), 2: ready(8000), 3: ready() }
  const w = mount(StickerThumb, { props: { fileId: 1, original: true } })
  expect(w.find('img').exists()).toBe(true)
  for (const fileId of [2, 3]) {
    await w.setProps({ fileId })
    expect([w.find('img').exists(), w.text()]).toEqual([false, '图片太大，点击显示'])
    await w.get('button').trigger('click')
    expect(w.find('img').exists()).toBe(true)
  }
  // 表情面板里是服务端做的缩略图
  expect(mount(StickerThumb, { props: { fileId: 2 } }).find('img').exists()).toBe(true)
})

it('直连收到的图片太大：不直接显示，点击照常看大图；服务端的缩略图不受影响', async () => {
  h.entries = { [-1]: ready(9000), [-2]: ready(4000), 5: ready() }
  const file = { name: 'a.png', size: 10, mime: 'image/png', kind: 'image' as const, width: 4, height: 3 }
  const card = (id: number) => mount(ImageCard, { props: { file: { ...file, id } } })
  const big = card(-1)
  expect([big.find('img').exists(), big.text()]).toEqual([false, '图片太大，点击查看'])
  await big.get('button').trigger('click')
  expect(big.emitted('open')).toHaveLength(1)
  for (const id of [-2, 5]) expect(card(id).find('img').exists()).toBe(true)
})
