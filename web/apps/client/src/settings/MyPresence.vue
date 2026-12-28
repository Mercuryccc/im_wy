<script setup lang="ts">
/**
 * 个人设置 · 在线状态（org.md「PUT /org/presence/me」）：在线（按有没有在用自动判断）、忙碌、离开，后两种可以写说明。
 * 点了就生效，对本人所有终端生效；换一种状态时不带上原来的说明。状态不推送，别的终端改了最多一分钟后跟上。
 */
import { computed, ref, watch } from 'vue'
import type { OrgSetPresenceRequest } from '@im/protocol'
import ImSeg from '../components/ImSeg.vue'
import { needsServer, serverDown } from '../im/direct'
import { presenceOf, presenceText, usePresence } from '../im/presence'
import { meId, setMyPresence } from '../im/session'

const OPTIONS = [
  { value: 'online', label: '在线' },
  { value: 'busy', label: '忙碌' },
  { value: 'away', label: '离开' },
]
const NOTE_MAX = 20

usePresence(() => (meId.value ? [meId.value] : []))

const mine = computed(() => presenceOf(meId.value))
/** 正在设的；没有设成功就回到原来的。 */
const setting = ref('')
/** 不是本人设的都算“在线”：自动判断的离开也在里面。还没取到时哪个都不选。 */
const picked = computed(() => setting.value || (mine.value ? (mine.value.manual ? mine.value.status : 'online') : ''))
const manual = computed(() => picked.value === 'busy' || picked.value === 'away')

const saved = computed(() => mine.value?.note ?? '')
const note = ref('')
watch(saved, (text) => (note.value = text), { immediate: true })
const changed = computed(() => note.value.trim() !== saved.value)

const desc = computed(() => {
  if (!mine.value) return '对你所有的终端生效'
  return manual.value ? `别人看到的是“${presenceText(meId.value)}”，要自己改回“在线”` : '有终端在用时显示在线，都没有在用时自动显示离开'
})

async function send(req: OrgSetPresenceRequest): Promise<void> {
  if (setting.value) return
  setting.value = req.status
  const ok = await setMyPresence(req)
  setting.value = ''
  if (ok) note.value = saved.value // 没有设成功时留着刚写的，可以再点一次
}

function choose(status: string): void {
  if (status !== picked.value) void send({ status })
}

function saveNote(): void {
  if (changed.value) void send({ status: picked.value, note: note.value.trim() })
}
</script>

<template>
  <section class="card mps">
    <div class="mpr">
      <span class="mpl">
        <b>在线状态</b>
        <small>{{ serverDown ? needsServer('设置在线状态') : desc }}</small>
      </span>
      <ImSeg
        v-if="!serverDown"
        :model-value="picked"
        :options="OPTIONS"
        aria-label="在线状态"
        @update:model-value="choose"
      />
    </div>
    <form
      v-if="manual && !serverDown"
      class="mpr"
      @submit.prevent="saveNote"
    >
      <span class="mpl">
        <b>说明</b>
        <small>跟在状态后面，最多 {{ NOTE_MAX }} 个字</small>
      </span>
      <input
        v-model="note"
        class="ipt ipt-sm"
        type="text"
        :maxlength="NOTE_MAX"
        placeholder="例如：会议中"
        aria-label="状态说明"
      >
      <button
        v-if="changed"
        type="submit"
        class="btn btn-sm btn-p"
      >
        保存
      </button>
    </form>
  </section>
</template>

<style scoped>
.mps {
  padding: 0 20px;
}
.mpr {
  min-height: 64px;
  padding: 12px 0;
  display: flex;
  align-items: center;
  gap: 12px;
}
.mpr + .mpr {
  border-top: 1px solid var(--hl);
}
.mpl {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.mpl b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  color: var(--ink);
}
.mpl small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.mpr .ipt {
  width: 280px;
  max-width: 50%;
}
</style>
