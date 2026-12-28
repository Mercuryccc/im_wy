import { flushPromises, mount } from '@vue/test-utils'
import { expect, it } from 'vitest'
import { track } from '../../test/support'
import ImDialog from '../ImDialog.vue'

async function focused(props: object, slot?: string): Promise<string> {
  const w = track(mount(ImDialog, { props: { title: '标题', body: '说明', ...props }, slots: slot ? { default: slot } : {}, attachTo: document.body }))
  await flushPromises()
  const at = document.activeElement as HTMLElement
  expect(w.element.contains(at)).toBe(true)
  return at.id || at.textContent!.trim()
}

it('打开后焦点在能直接操作的地方：第一个输入框，没有就是确认；危险操作是取消', async () => {
  expect(await focused({}, '<button>别的</button><input id="off" disabled><input id="name">')).toBe('name')
  expect(await focused({ confirmText: '发送' })).toBe('发送')
  expect(await focused({ confirmText: '删除', danger: true })).toBe('取消')
})

it('底部的按钮不能点时，焦点在弹窗本身', async () => {
  const w = track(mount(ImDialog, { props: { title: '标题', busy: true }, attachTo: document.body }))
  await flushPromises()
  expect(document.activeElement).toBe(w.get('.mdl').element)
})
