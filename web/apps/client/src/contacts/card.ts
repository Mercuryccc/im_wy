/** 点群成员、消息里别人的头像弹出的小资料卡：整个界面同时只有一张，由 PersonCard 显示。 */
import { shallowRef } from 'vue'

export interface PersonTarget {
  id: number
  /** 点的地方显示的姓名：资料还没取到、看不到时用它。 */
  name: string
  /** 点的那个头像或成员行，卡片贴着它。 */
  anchor: HTMLElement
}

export const card = shallowRef<PersonTarget>()

/** 再点同一处收起。 */
export function togglePerson(id: number, name: string, anchor: HTMLElement): void {
  card.value = card.value?.anchor === anchor ? undefined : { id, name, anchor }
}
