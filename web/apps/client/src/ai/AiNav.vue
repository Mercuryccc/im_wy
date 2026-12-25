<script setup lang="ts">
/** AI 助手的二级栏（原型 AI 的 .cl）：新对话、模式（对话、问文件库）、按时间分组的对话列表，底部是今日额度。 */
import { computed, onBeforeUnmount, ref } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import { aiQuotaPct } from '../im/ai'
import { aiMode } from '../im/ai-mode'
import { activeConvId, aiConvs, newAiChat, openConversation } from '../im/session'
import { groupChats } from './chats'

const MODES = [{ id: 'chat', name: '对话', icon: 'chat' }, { id: 'kb', name: '知识库问答', icon: 'book' }] as const

const now = ref(Date.now())
const clock = setInterval(() => (now.value = Date.now()), 60_000)
onBeforeUnmount(() => clearInterval(clock))

const groups = computed(() => groupChats(aiConvs.value, now.value))
const pct = computed(() => (aiQuotaPct.value === undefined ? undefined : Math.min(100, Math.round(aiQuotaPct.value))))
const tone = computed(() => (pct.value === undefined || pct.value < 80 ? '' : pct.value < 100 ? 's-warn' : 's-bad'))
</script>

<template>
  <section
    class="cl"
    aria-label="AI 对话记录"
  >
    <div class="clh">
      <div class="clt">
        <h1>AI 助手</h1>
        <button
          type="button"
          class="btn"
          @click="newAiChat"
        >
          <ImIcon
            name="plus"
            :size="16"
          />新对话
        </button>
      </div>
      <div
        class="seg sgf"
        role="group"
        aria-label="模式"
      >
        <button
          v-for="m in MODES"
          :key="m.id"
          type="button"
          :aria-pressed="aiMode === m.id"
          @click="aiMode = m.id"
        >
          <ImIcon
            :name="m.icon"
            :size="16"
          />{{ m.name }}
        </button>
      </div>
    </div>
    <div class="cv">
      <template
        v-for="group in groups"
        :key="group.label"
      >
        <span class="lb grp">{{ group.label }}</span>
        <button
          v-for="item in group.items"
          :key="item.conv.id"
          type="button"
          class="cli hrw"
          :aria-current="item.conv.id === activeConvId ? 'true' : undefined"
          @click="$event.detail > 1 || openConversation(item.conv.id, 'ai')"
        >
          <ImIcon
            :name="item.feature === 'kb' ? 'book' : 'chat'"
            :size="18"
          />
          <span class="ht">
            <b
              class="ell"
              :title="item.title"
            >{{ item.title }}</b>
            <small class="ell num">{{ item.note }}</small>
          </span>
          <span
            v-if="item.conv.unread"
            class="bdg num"
          >{{ item.conv.unread > 99 ? '99+' : item.conv.unread }}</span>
        </button>
      </template>
      <p
        v-if="!groups.length"
        class="help none"
      >
        还没有对话，在右边直接提问
      </p>
    </div>
    <section
      v-if="pct !== undefined"
      class="card sec quota"
      aria-label="今日额度"
    >
      <div class="sech">
        <span class="lb">今日额度</span><span class="qv num">已用 {{ pct }}%</span>
      </div>
      <div
        class="prog"
        :class="tone"
        role="img"
        :aria-label="`今日额度已用 ${pct}%`"
      >
        <i :style="{ width: `${pct}%` }" />
      </div>
      <p class="help">
        每人每日额度由管理员设置
      </p>
    </section>
  </section>
</template>

<style scoped>
.sgf {
  display: grid;
  grid-template-columns: 1fr 1fr;
}
.sgf > button {
  justify-content: center;
  white-space: nowrap;
}
.cv {
  overflow-y: auto;
}
.grp {
  padding: 12px 12px 6px;
}
.hrw {
  width: 100%;
  background: none;
  text-align: left;
  font-weight: 400;
}
.hrw:hover {
  background: var(--hv);
}
.hrw[aria-current='true'] {
  background: var(--sel);
}
.ht {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.hrw b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
}
.hrw small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.none {
  margin: 0;
  padding: 12px;
}
.quota {
  flex: none;
  margin: 8px 0;
}
.qv {
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
  color: var(--ink2);
}
.quota .help {
  margin: 0;
}
</style>
