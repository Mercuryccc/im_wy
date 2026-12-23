<script setup lang="ts">
/**
 * 服务器连接中断、恢复后补传时标题栏下面的一条（原型 Offline 的 .dgb，40 高）。
 * 浏览器端、直连用不了的桌面端也会降级，只是不能直连收发，文字不同。
 */
import { computed } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import { im } from '../client'
import { backlogText, directOn, resync, resyncing, retries, serverDown } from '../im/direct'

const progress = computed(() => {
  const p = resync.value
  const total = p ? p.messages + p.files : 0
  return p && total ? { text: `${p.done} / ${total}`, percent: Math.round((p.done / total) * 100), what: backlogText(p) } : undefined
})
</script>

<template>
  <div
    v-if="serverDown"
    class="dgb"
    role="status"
  >
    <ImIcon
      name="warn"
      class="bi"
      :size="18"
    />
    <template v-if="directOn">
      <b>服务器连接中断，已切换到局域网直连。</b>
      <span class="ell bt">单聊、群聊可继续收发，文件可直接传输；建群、公告、文件库和 AI 暂不可用。服务器恢复后自动补传。</span>
    </template>
    <template v-else>
      <b>服务器连接中断。</b>
      <span class="ell bt">现在发的消息会在恢复后自动发出；建群、公告、文件库和 AI 暂不可用。</span>
    </template>
    <span
      v-if="retries"
      class="br num"
    ><ImIcon
      name="refresh"
      :size="14"
    />正在重连 · 第 {{ retries }} 次</span>
    <button
      type="button"
      class="btn btn-sm"
      @click="im.retryNow()"
    >
      立即重试
    </button>
  </div>
  <div
    v-else-if="resyncing"
    class="dgb s-info"
    role="status"
  >
    <ImIcon
      name="refresh"
      class="bi"
      :size="18"
    />
    <b>已重新连上服务器，正在补传直连期间的{{ progress ? ` ${progress.what}` : '消息' }}。</b>
    <span class="ell bt">补传完自动退出直连，期间可以照常聊天。</span>
    <span
      v-if="progress"
      class="br num"
    ><span
      class="prog s-info"
      aria-hidden="true"
    ><i :style="{ width: `${progress.percent}%` }" /></span>{{ progress.text }}</span>
  </div>
</template>

<style scoped>
.dgb {
  flex: 0 0 40px;
  margin: 0 8px 8px;
  padding: 0 6px 0 14px;
  border: 1px solid var(--warn-ln);
  border-radius: var(--r-ctl);
  background: var(--warn-bg);
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
}
.dgb .bi {
  flex: none;
  color: var(--warn-tx);
}
.dgb b {
  flex: none;
  font-weight: 700;
  color: var(--warn-tx);
}
.dgb .bt {
  flex: 1;
  min-width: 0;
  color: var(--ink2);
}
.dgb .br {
  flex: none;
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink2);
}
.dgb.s-info {
  padding-right: 14px;
  border-color: var(--info-ln);
  background: var(--info-bg);
}
.dgb.s-info .bi,
.dgb.s-info b {
  color: var(--info-tx);
}
.dgb .prog {
  width: 120px;
}
</style>
