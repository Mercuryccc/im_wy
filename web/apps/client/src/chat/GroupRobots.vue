<script setup lang="ts">
/** 群信息栏里的“群机器人”（原型 AppMessages）：本群有哪些、谁添加的；添加和管理在群设置里。 */
import { computed, ref, watch } from 'vue'
import type { Robot, RobotListResponse } from '@im/protocol'
import { im } from '../client'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'

const props = defineProps<{ convId: number; online: boolean }>()
const emit = defineEmits<{ manage: [] }>()

const FORMATS: Record<string, string> = { native: '本系统格式', wecom: '企业微信格式', dingtalk: '钉钉格式' }

const res = ref<RobotListResponse>()
const failed = ref(false)
let token = 0

const robots = computed(() => res.value?.items ?? [])
const blocked = computed(() => {
  if (!res.value?.blocked_reason) return ''
  return res.value.blocked_reason === 'robot_dept_not_allowed' ? '本群所在部门不能使用群机器人' : '系统管理员已关闭群机器人'
})
const hint = computed(() => {
  if (blocked.value) return blocked.value
  if (res.value) return '还没有机器人'
  return failed.value ? '群机器人没有取到' : '正在读取…'
})

function about(r: Robot): string {
  return [r.desc, FORMATS[r.format], `${r.created_by.display_name}添加`].filter(Boolean).join(' · ')
}

watch(
  () => [props.convId, props.online] as const,
  async ([id, online], was) => {
    if (id !== was?.[0]) {
      res.value = undefined
      failed.value = false
    }
    const mine = ++token
    if (!online) {
      failed.value = !res.value
      return
    }
    try {
      const got = await im.convs.robots(id)
      if (mine === token) res.value = got
    } catch {
      // 已经显示的留着
      if (mine === token) failed.value = !res.value
    }
  },
  { immediate: true },
)
</script>

<template>
  <section class="card sec is">
    <div class="sech">
      <span class="lb">群机器人<span
        v-if="robots.length"
        class="num"
      >{{ robots.length }}</span></span>
      <button
        v-if="res?.can_manage && !blocked"
        type="button"
        class="lk"
        @click="emit('manage')"
      >
        {{ robots.length ? '管理群机器人' : '添加机器人' }}
      </button>
    </div>
    <div
      v-for="r in robots"
      :key="r.id"
      class="bot"
    >
      <ImFace
        :name="r.name"
        shape="square"
        :size="32"
        aria-hidden="true"
      />
      <span>
        <b>{{ r.name }}<span
          v-if="r.status !== 'active'"
          class="tg"
        >已停用</span></b>
        <small
          class="ell"
          :title="about(r)"
        >{{ about(r) }}</small>
      </span>
    </div>
    <p
      v-if="!robots.length || blocked"
      class="ip"
    >
      {{ hint }}
    </p>
    <p
      v-else
      class="by"
    >
      <ImIcon
        name="info"
        :size="14"
      />
      <span>群主和群管理员可以添加或移除机器人；机器人只能往群里发消息，读不到群聊内容。</span>
    </p>
  </section>
</template>

<style scoped>
.sech .lb .num {
  margin-left: 6px;
  letter-spacing: 0;
  color: var(--ink2);
}
.bot {
  display: flex;
  align-items: center;
  gap: 12px;
}
.bot > span:last-child {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.bot b {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.bot .tg {
  margin-left: 8px;
}
.bot small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ip,
.by {
  margin: 0;
  color: var(--ink3);
}
.ip {
  font-size: 13px;
  line-height: 22px;
}
.by {
  display: flex;
  gap: 8px;
  font-size: 12px;
  line-height: 18px;
}
.by svg {
  flex: none;
  margin-top: 2px;
}
</style>
