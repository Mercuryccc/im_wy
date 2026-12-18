/**
 * 通讯录二级栏（组织架构树、我的群组）和主区（成员表、资料卡）共用的选择状态：
 * 当前部门、搜索词、选中的人。放在模块里，两个组件各取各的。
 */
import { ref } from 'vue'

/** 当前部门；0 表示还没选（通讯录取到后设为根部门）。 */
export const deptId = ref(0)
export const query = ref('')
export const selectedUserId = ref<number | undefined>(undefined)
