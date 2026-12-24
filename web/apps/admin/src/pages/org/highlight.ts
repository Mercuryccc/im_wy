import { nextTick, ref, type Ref } from 'vue'

type Select = { states: { hoveringIndex: number } }
/** el-tree-select 把里面的 el-select 放在 selectRef。 */
type Picker = Select | { selectRef?: Select }

/**
 * 多选框去掉高亮，免得按回车动到没点过的：
 * - 选人的：已选的人从候选里拿掉以后，高亮会落到别的人身上，再按一次回车就把他多选进来；
 * - 选部门的：筛选以后高亮放在最后选中的部门上，筛掉了看不见也一样，按回车就把它去掉。
 * 选中一个、改了关键词（输入法上屏的也算）以后都要调。hoveringIndex 是组件内部状态，升级 Element Plus 后靠选人框的测试守住。
 */
export function useHighlight(): { select: Ref<Picker | undefined>; clear: () => Promise<void> } {
  const select = ref<Picker>()
  const drop = (): void => {
    const inner = select.value && ('states' in select.value ? select.value : select.value.selectRef)
    if (inner) inner.states.hoveringIndex = -1
  }
  /** 组件筛选完，在 nextTick 里才放高亮：马上去掉一次，等它放完再去掉一次。 */
  const clear = async (): Promise<void> => {
    drop()
    await nextTick()
    await nextTick()
    drop()
  }
  return { select, clear }
}
