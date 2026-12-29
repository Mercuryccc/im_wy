<script setup lang="ts">
/**
 * 个人设置 · 本地数据（原型 Settings，只有桌面端）：本地库的大小、待补传的条数、清理聊天记录缓存。
 * 清理只删服务端还取得回来的；没发出去的、待补传的留在本机，有这些时写明。没连上服务器时不能清：删了取不回来。
 * 原型还有“图片和文件缓存”：本机没有这样一份可以整个删掉的缓存（直连收到的图片服务端可能还没有），不列。
 */
import { computed, onMounted, onScopeDispose, ref, watch } from 'vue'
import { formatFileSize, type LocalUsage } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { desktopStore } from '../desktop/local-store'
import { backlog, connected, resyncing } from '../im/direct'
import { toast, toastError } from '../im/notify'
import { clearMessageCache } from '../im/session'

const usage = ref<LocalUsage>()
const state = ref<'loading' | 'ready' | 'memory' | 'failed'>('loading')
const busy = ref(false)

async function load(): Promise<void> {
  try {
    usage.value = await desktopStore?.usage?.()
    state.value = usage.value ? 'ready' : 'memory'
  } catch {
    state.value = 'failed'
  }
}
onMounted(load)

/** 补传时进度一直在变，每次重取都要把消息表看一遍、别的读写跟着等：攒这么久取一次。 */
const RELOAD_MS = 3000
let timer: ReturnType<typeof setTimeout> | undefined
// 断开、恢复、补传时条数会变；清理途中由它自己重取
watch([connected, resyncing, backlog], () => {
  timer ??= setTimeout(async () => {
    if (!busy.value) await load()
    timer = undefined
  }, RELOAD_MS)
})
onScopeDispose(() => clearTimeout(timer))

/** 只存在本机的，清理时留下。 */
const keeping = computed(() => {
  const u = usage.value
  if (!u) return ''
  const parts = [
    u.unsent && `${u.unsent} 条没有发出去`,
    u.waiting && `${u.waiting} 条待补传`,
    u.refused && `${u.refused} 条服务器没有收下`,
  ].filter(Boolean)
  return parts.length ? `有 ${parts.join('、')}的消息只存在本机，清理时会留下。` : ''
})

async function clear(): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    const before = (await desktopStore?.usage?.())?.bytes ?? 0
    await clearMessageCache()
    await load()
    const freed = before - (usage.value?.bytes ?? before)
    toast(freed > 0 ? `已清理聊天记录缓存，释放 ${formatFileSize(freed)}` : '已清理聊天记录缓存', 'ok')
  } catch (e) {
    await load() // 可能已经清掉了一部分
    toastError(e, '没有清理完，请再试一次')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div
    v-if="state !== 'ready' || !usage"
    class="note"
  >
    <ImIcon
      name="info"
      :size="16"
    />
    <span v-if="state === 'memory'">本机的数据库没有打开，这次登录的聊天记录只在内存里，退出后不保留，没有需要清理的缓存。</span>
    <span v-else>{{ state === 'failed' ? '本地数据没有读到。' : '正在读取…' }}</span>
    <button
      v-if="state === 'failed'"
      type="button"
      class="lk"
      @click="load"
    >
      重试
    </button>
  </div>
  <template v-else>
    <section class="card ld">
      <div class="ldr">
        <span class="ldl">
          <b>聊天记录缓存</b>
          <small>清理后可从服务器重新拉取：每个会话自动拉回最近约 200 条，更早的要联网往前翻才有，断网时看不到、也搜不到</small>
          <small v-if="keeping">{{ keeping }}</small>
        </span>
        <span class="ldv num">{{ formatFileSize(usage.bytes) }}</span>
        <span
          v-if="busy || !connected"
          class="ldw"
        >{{ busy ? '正在清理…' : '连上服务器后可以清理' }}</span>
        <button
          v-else
          type="button"
          class="btn btn-sm"
          @click="clear"
        >
          清理
        </button>
      </div>
      <div class="ldr">
        <span class="ldl">
          <b>降级期间待补传</b>
          <small>与服务器恢复连接后自动上传</small>
        </span>
        <span class="ldv num">{{ usage.waiting }} 条</span>
      </div>
    </section>
    <div class="note">
      <ImIcon
        name="shield"
        :size="16"
      />
      <span>本机缓存的消息和文件用本机密钥加密保存，其他账号和其他电脑打不开；电脑丢了，马上告诉系统管理员，可以远程清除这台电脑上的聊天数据。</span>
    </div>
  </template>
</template>

<style scoped>
.ld {
  padding: 0 20px;
}
.ldr {
  min-height: 64px;
  padding: 12px 0;
  display: flex;
  align-items: center;
  gap: 12px;
}
.ldr + .ldr {
  border-top: 1px solid var(--hl);
}
.ldl {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.ldl b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  color: var(--ink);
}
.ldl small,
.ldw {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.ldv {
  flex: none;
  font-size: 14px;
  line-height: 22px;
  color: var(--ink2);
}
.ldw,
.ldr .btn {
  flex: none;
}
</style>
