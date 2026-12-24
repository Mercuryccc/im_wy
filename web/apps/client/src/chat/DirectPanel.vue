<script setup lang="ts">
/**
 * 聊天区右侧的“直连状态”（原型 Offline 的 aside.info）：服务器、局域网在线人数、待补传的数量、暂不可用的功能。
 * 降级时和恢复后补传时代替群信息栏。
 */
import { computed } from 'vue'
import { formatMessageTime } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { im } from '../client'
import { backlog, backlogText, directOn, directProblem, lastOnlineAt, reachCount, resync, retries, serverDown } from '../im/direct'

const emit = defineEmits<{ close: [] }>()

const OFF = ['建群和改成员', '公告', '文件库', '应用消息', 'AI 助手', '浏览器端']

const lastLine = computed(() =>
  [lastOnlineAt.value ? `最后一次连上：${formatMessageTime(lastOnlineAt.value, Date.now())}` : '', retries.value ? `已重连 ${retries.value} 次` : '']
    .filter(Boolean)
    .join(' · '),
)
const total = computed(() => (resync.value ? resync.value.messages + resync.value.files : 0))
const percent = computed(() => (total.value ? Math.round((resync.value!.done / total.value) * 100) : 0))
const queued = computed(() => resync.value ?? backlog.value)
</script>

<template>
  <aside
    class="info"
    aria-label="直连状态"
  >
    <div class="inh">
      <h2>直连状态</h2>
      <button
        type="button"
        class="ib"
        aria-label="收起直连状态"
        title="收起直连状态"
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
        <div class="sech">
          <span class="lb">服务器</span>
          <span
            class="st"
            :class="serverDown ? 's-bad' : 's-ok'"
          ><i />{{ serverDown ? '不可达' : '已连接' }}</span>
        </div>
        <div class="kv">
          <ImIcon
            name="server"
            :size="20"
          />
          <span>
            <b>{{ serverDown ? '正在重连' : '已重新连上' }}</b>
            <small class="num">{{ serverDown ? lastLine : '直连期间的消息正在补传' }}</small>
          </span>
        </div>
        <button
          v-if="serverDown"
          type="button"
          class="btn btn-sm rtb"
          @click="im.retryNow()"
        >
          <ImIcon
            name="refresh"
            :size="14"
          />立即重试
        </button>
      </section>

      <section
        v-if="serverDown"
        class="card sec is"
      >
        <div class="sech">
          <span class="lb">局域网在线</span>
          <span
            class="st"
            :class="directOn ? 's-ok' : 's-bad'"
          ><i />{{ directOn ? '直连正常' : '不能直连' }}</span>
        </div>
        <div class="kv">
          <ImIcon
            name="direct"
            :size="20"
          />
          <span v-if="directOn">
            <b class="num">{{ reachCount.total }} 人</b>
            <small class="num">本网段 {{ reachCount.lan }} 人，其他网段 {{ reachCount.other }} 人</small>
          </span>
          <span v-else>
            <b>不能直连收发</b>
            <small>{{ directProblem || '这台电脑没有可用的直连证书' }}，消息等服务器恢复后发出。</small>
          </span>
        </div>
      </section>

      <section class="card sec is">
        <div class="sech">
          <span class="lb">待补传到服务器</span>
          <span class="st s-info"><i />{{ serverDown ? '排队中' : '补传中' }}</span>
        </div>
        <div class="kv">
          <ImIcon
            name="upload"
            :size="20"
          />
          <span>
            <b class="num">{{ queued.messages ? backlogText(queued) : '没有' }}</b>
            <small>恢复后自动上传，服务器去重并按时间合并，补传完再退出直连。</small>
          </span>
        </div>
        <div
          v-if="total"
          class="qp"
        >
          <span
            class="prog s-info"
            role="progressbar"
            aria-valuemin="0"
            :aria-valuemax="total"
            :aria-valuenow="resync!.done"
            :aria-label="`已补传 ${resync!.done} / ${total}`"
          ><i :style="{ width: `${percent}%` }" /></span>
          <span class="num">已补传 {{ resync!.done }} / {{ total }}</span>
        </div>
      </section>

      <section
        v-if="serverDown"
        class="card sec is"
      >
        <div class="sech">
          <span class="lb">暂不可用</span>
        </div>
        <div class="offs">
          <span
            v-for="name in OFF"
            :key="name"
            class="st s-neu"
          ><ImIcon
            name="lock"
            :size="12"
          />{{ name }}</span>
        </div>
        <p class="ofn">
          需要服务器的功能先停用，恢复后自动可用，不用重新登录。
        </p>
      </section>
    </div>
  </aside>
</template>

<style scoped>
.ibody {
  overflow-y: auto;
}
.is {
  flex: none;
}
.kv {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}
.kv > svg {
  flex: none;
  margin-top: 1px;
  color: var(--ink3);
}
.kv > span {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.kv b {
  font-size: 15px;
  line-height: 22px;
  font-weight: 500;
  color: var(--ink);
}
.kv small,
.ofn {
  margin: 0;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.rtb {
  align-self: flex-start;
  margin-left: 32px;
}
.qp {
  margin-left: 32px;
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 12px;
  line-height: 18px;
  color: var(--info-tx);
}
.qp .prog {
  flex: 1;
}
.offs {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.offs .st {
  gap: 4px;
}
</style>
