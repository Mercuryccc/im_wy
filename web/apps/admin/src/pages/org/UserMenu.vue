<script setup lang="ts">
/** 人员一行末尾的“…”菜单。原型只画了按钮，菜单项按接口补：重置密码、解除锁定、设置角色、禁用或恢复。 */
import type { AdminUser } from '@im/protocol'
import { computed } from 'vue'
import { useAuthStore } from '../../auth'
import MenuIcon from '../../components/MenuIcon.vue'
import type { Blocked, UserAction } from './limits'

const props = defineProps<{ user: AdminUser; blocked: Blocked }>()
const emit = defineEmits<{ action: [action: UserAction] }>()

const auth = useAuthStore()
type Icon = 'key' | 'unlock' | 'shield' | 'lock' | 'check' | 'swap'
const items = computed(() => {
  const list: Array<{ key: UserAction; icon: Icon; text: string; danger?: boolean }> = [{ key: 'reset', icon: 'key', text: '重置密码' }]
  if (auth.isSysadmin && props.user.state === 'locked') list.push({ key: 'unlock', icon: 'unlock', text: '解除锁定' })
  if (auth.isSysadmin) list.push({ key: 'roles', icon: 'shield', text: '设置角色' })
  if (props.user.state === 'disabled') list.push({ key: 'finish', icon: 'swap', text: '继续处理群和共享' }, { key: 'enable', icon: 'check', text: '恢复账号' })
  else list.push({ key: 'disable', icon: 'lock', text: '禁用账号', danger: true })
  return list.map((i) => ({ ...i, why: props.blocked(i.key, props.user) }))
})
</script>

<template>
  <el-dropdown
    trigger="click"
    placement="bottom-end"
    @command="(key: UserAction) => emit('action', key)"
  >
    <button
      type="button"
      class="more"
      :aria-label="`${user.display_name}的更多操作`"
    >
      <MenuIcon
        name="more"
        :size="16"
      />
    </button>
    <template #dropdown>
      <el-dropdown-menu>
        <el-dropdown-item
          v-for="i in items"
          :key="i.key"
          :command="i.key"
          :disabled="!!i.why"
          :title="i.why"
          :class="{ 'is-danger': i.danger }"
        >
          <MenuIcon
            :name="i.icon"
            :size="16"
          />{{ i.text }}
        </el-dropdown-item>
      </el-dropdown-menu>
    </template>
  </el-dropdown>
</template>

<style scoped>
.more { width: 32px; height: 32px; margin: 0 -8px 0 4px; padding: 0; border: 0; border-radius: var(--r-ctl-sm); background: none; color: var(--ink2); display: inline-flex; align-items: center; justify-content: center; cursor: pointer; }
.more:hover { background: var(--hv); }
</style>
