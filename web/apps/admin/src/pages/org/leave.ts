/** 初始密码只给一次：请求还没返回，或密码还没确认保存时，离开页面前先问；关闭、刷新标签页用浏览器自带的提醒。 */
import { onBeforeUnmount, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { confirmDanger } from '../../components/common'

/** unsaved 返回 true 时要问。在页面组件的 setup 里调用。 */
export function guardPasswords(unsaved: () => boolean): void {
  onBeforeRouteLeave(() => !unsaved() || confirmDanger('初始密码还没有保存，离开这个页面？', { title: '离开页面', detail: '离开后无法再看到，要再重置一次密码才行。', confirmText: '离开', leaving: true }))
  const warn = (e: BeforeUnloadEvent): void => e.preventDefault()
  const off = (): void => window.removeEventListener('beforeunload', warn)
  watch(unsaved, (on) => (on ? window.addEventListener('beforeunload', warn) : off()))
  onBeforeUnmount(off)
}
