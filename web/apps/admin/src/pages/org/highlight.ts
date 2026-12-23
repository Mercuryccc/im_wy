import { ref, type Ref } from 'vue'

type Select = { states: { hoveringIndex: number } }

/**
 * 选人框去掉高亮：已选的人从候选里拿掉以后，el-select 的高亮会落到别的人身上，再按一次回车就多选进一个没点过的人。
 * 选中一个人、改了关键词以后都要调。hoveringIndex 是组件内部状态，升级 Element Plus 后靠选人框的测试守住。
 */
export function useHighlight(): { select: Ref<Select | undefined>; clear: () => void } {
  const select = ref<Select>()
  const clear = (): void => {
    if (select.value) select.value.states.hoveringIndex = -1
  }
  return { select, clear }
}
