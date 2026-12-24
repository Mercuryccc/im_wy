<script setup lang="ts">
/**
 * 应用会话右侧的“应用信息”（原型 AppMessages 的 .info）：名称和说明、能做什么、不能做什么、消息免打扰。
 * 原型的“最近推送”是 V2 审批助手的内容，V1 没有；“受审计管理”与 V1 不设审计员不符，不写。
 */
import { computed } from 'vue'
import type { OpenAppProfile } from '@im/protocol'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImSwitch from '../components/ImSwitch.vue'

const props = defineProps<{
  name: string
  icon?: string
  /** 还没查到、没有权限看时没有。 */
  app?: OpenAppProfile
  muted: boolean
}>()
const emit = defineEmits<{ close: []; 'update:muted': [muted: boolean] }>()

const about = computed(() => [props.app?.builtin && '本系统自带', props.app?.desc].filter(Boolean).join(' · ') || '应用通知')
const lists = computed(() =>
  [
    { title: '能做什么', items: props.app?.can_do ?? [], icon: 'check' as const },
    { title: '不能做什么', items: props.app?.cannot_do ?? [], icon: 'x-circle' as const },
  ].filter((x) => x.items.length),
)
</script>

<template>
  <aside
    class="info"
    aria-label="应用信息"
  >
    <div class="inh">
      <h2>应用信息</h2>
      <button
        type="button"
        class="ib"
        aria-label="收起应用信息"
        title="收起应用信息"
        @click="emit('close')"
      >
        <ImIcon
          name="collapse"
          :size="20"
        />
      </button>
    </div>
    <div class="ibody">
      <section class="card sec is">
        <div class="apid">
          <ImFace
            :name="name"
            :icon="icon"
            shape="square"
            :size="44"
            aria-hidden="true"
          />
          <span>
            <b>{{ name }}<span
              v-if="app?.status === 'disabled'"
              class="tg"
            >已停用</span></b>
            <small>{{ about }}</small>
          </span>
        </div>
        <div
          v-for="l in lists"
          :key="l.title"
          class="cap"
        >
          <span class="lb">{{ l.title }}</span>
          <p
            v-for="(text, i) in l.items"
            :key="i"
          >
            <ImIcon
              :name="l.icon"
              :size="16"
              :class="l.icon === 'check' ? 'tx-ok' : 'c-ink3'"
            /><span>{{ text }}</span>
          </p>
        </div>
      </section>

      <section class="card sec is">
        <div class="sech">
          <span class="lb">设置</span>
        </div>
        <div class="setr">
          <span id="lb-app-mute">消息免打扰</span>
          <ImSwitch
            :model-value="muted"
            aria-labelledby="lb-app-mute"
            @update:model-value="emit('update:muted', $event)"
          />
        </div>
        <p class="by">
          开启后仍会收到消息，只是不弹窗、不响铃。
        </p>
      </section>
    </div>
  </aside>
</template>

<style scoped>
.ibody {
  overflow-y: auto;
}
.apid {
  display: flex;
  align-items: center;
  gap: 12px;
}
.apid > span:last-child {
  min-width: 0;
  display: flex;
  flex-direction: column;
  overflow-wrap: anywhere;
}
.apid b {
  font-size: 15px;
  line-height: 22px;
  font-weight: 500;
}
.apid .tg {
  margin-left: 8px;
}
.apid small,
.by {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.cap {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.cap p {
  margin: 0;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 13px;
  line-height: 22px;
  color: var(--ink);
}
.cap svg {
  flex: none;
  margin-top: 3px;
}
.setr {
  height: 40px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
}
.by {
  margin: 0;
}
</style>
