/**
 * 通讯录二级栏（组织架构树、我的群组）和主区（成员表、资料卡）共用的选择状态：
 * 当前部门、搜索词、选中的人。放在模块里，两个组件各取各的。
 */
import { ref, watch } from 'vue'
import { meId } from '../im/session'

/** 当前部门；0 表示还没选（通讯录取到后设为根部门）。 */
export const deptId = ref(0)
export const query = ref('')
export const selectedUserId = ref<number | undefined>(undefined)

// 退出登录：下一个人不该看到上一个人查过谁
watch(meId, (id) => {
  if (id) return
  deptId.value = 0
  query.value = ''
  selectedUserId.value = undefined
})
