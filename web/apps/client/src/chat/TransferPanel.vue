<script setup lang="ts">
/**
 * 传输列表（原型 FileTransfer 右侧的 aside.info）：进行中（含暂停、网络中断、失败）、已完成（上传与本次打开页面后的下载），
 * 最后一张卡片说明断点续传。进行中的上传点一下打开它所在的会话（那里的上传卡片可以暂停、继续、取消）；
 * 桌面端的下载没有别的地方可以操作，“继续”“重试”“取消”放在这里。
 */
import { computed } from 'vue'
import { downloadListText, downloadView, fileBadge, uploadView, type UploadSnapshot } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import { isDesktop } from '../desktop/bridge'
import { fileErrorText, type DownloadRecord } from '../im/transfers'

const props = defineProps<{
  uploads: UploadSnapshot[]
  downloads: DownloadRecord[]
}>()

const desktop = isDesktop()
const emit = defineEmits<{
  close: []
  open: [convId: number]
  resume: [key: string]
  cancel: [key: string]
}>()

interface Item {
  key: string
  name: string
  badge: { cls: string; label: string }
  text: string
  warn: boolean
  percent?: number
  tone?: string
  convId?: number
  at: number
  /** 下载：能做的操作。 */
  ops?: { resume?: string; cancel: boolean }
}

const downs = computed(() =>
  props.downloads.map((d) => {
    const v = d.job && downloadView(d.job, fileErrorText)
    const item: Item = { key: d.key, name: d.name, badge: fileBadge(d.name), text: v?.text ?? downloadListText(d.size, d.at), warn: !!v?.warn, percent: v?.percent, tone: v?.tone, at: d.at }
    if (v) item.ops = { resume: v.resumeLabel, cancel: v.canCancel }
    return { item, active: v?.group === 'active' }
  }),
)

const active = computed<Item[]>(() => [
  ...props.uploads
    .map((s) => ({ s, v: uploadView(s) }))
    .filter(({ v }) => v.group === 'active')
    .map(({ s, v }) => ({
      key: s.id,
      name: s.name,
      badge: fileBadge(s.name),
      text: v.listText,
      warn: v.textTone === 'wn' || v.textTone === 'bad',
      percent: v.percent,
      tone: v.tone,
      convId: (s.meta as { convId?: number } | undefined)?.convId,
      at: s.createdAt,
    })),
  ...downs.value.filter((d) => d.active).map((d) => d.item),
])

const done = computed<Item[]>(() => {
  const ups = props.uploads
    .filter((s) => s.phase === 'done')
    .map((s) => ({
      key: s.id,
      name: s.name,
      badge: fileBadge(s.name),
      text: uploadView(s).listText,
      warn: false,
      convId: (s.meta as { convId?: number } | undefined)?.convId,
      at: s.finishedAt ?? s.createdAt,
    }))
  return [...ups, ...downs.value.filter((d) => !d.active).map((d) => d.item)].sort((a, b) => b.at - a.at)
})
</script>

<template>
  <aside
    class="info xfer"
    aria-label="传输列表"
  >
    <div class="inh">
      <h2>传输列表</h2>
      <button
        type="button"
        class="ib"
        aria-label="收起传输列表"
        title="收起传输列表"
        @click="emit('close')"
      >
        <ImIcon
          name="collapse"
          :size="20"
        />
      </button>
    </div>
    <div class="ibody">
      <section
        v-if="active.length"
        class="card sec is"
      >
        <div class="sech">
          <span class="lb">进行中<span class="num">{{ active.length }}</span></span>
        </div>
        <div class="tql">
          <component
            :is="it.ops ? 'div' : 'button'"
            v-for="it in active"
            :key="it.key"
            :type="it.ops ? undefined : 'button'"
            class="tq"
            :title="it.convId ? '打开所在的会话' : undefined"
            @click="it.convId && emit('open', it.convId)"
          >
            <span
              class="ft"
              :class="it.badge.cls || 'oth'"
              aria-hidden="true"
            >{{ it.badge.label }}</span>
            <span class="tqb">
              <b class="ell">{{ it.name }}</b>
              <span
                class="prog"
                :class="it.tone"
                aria-hidden="true"
              ><i :style="{ width: `${it.percent}%` }" /></span>
              <small
                class="num"
                :class="{ 'tx-warn': it.warn }"
              >{{ it.text }}</small>
              <span
                v-if="it.ops && (it.ops.resume || it.ops.cancel)"
                class="ops"
              >
                <button
                  v-if="it.ops.resume"
                  type="button"
                  class="btn btn-t btn-sm"
                  :aria-label="`${it.ops.resume}下载 ${it.name}`"
                  @click="emit('resume', it.key)"
                >{{ it.ops.resume }}</button>
                <button
                  v-if="it.ops.cancel"
                  type="button"
                  class="btn btn-t btn-sm"
                  :aria-label="`取消下载 ${it.name}`"
                  @click="emit('cancel', it.key)"
                >取消</button>
              </span>
            </span>
          </component>
        </div>
      </section>

      <section
        v-if="done.length"
        class="card sec is"
      >
        <div class="sech">
          <span class="lb">已完成<span class="num">{{ done.length }}</span></span>
        </div>
        <div class="tql">
          <div
            v-for="it in done"
            :key="it.key"
            class="tq"
          >
            <span
              class="ft"
              :class="it.badge.cls || 'oth'"
              aria-hidden="true"
            >{{ it.badge.label }}</span>
            <span class="tqb">
              <b class="ell">{{ it.name }}</b>
              <small class="num">{{ it.text }}</small>
            </span>
          </div>
        </div>
      </section>

      <p
        v-if="!active.length && !done.length"
        class="empty"
      >
        还没有传输记录。发文件可以点输入框下面的“发送文件”，或者直接把文件拖到聊天区。
      </p>

      <section class="card sec is">
        <div class="sech">
          <span class="lb">断点续传</span>
        </div>
        <ul class="tips">
          <li>文件分片上传，断网、休眠或重启后从断点继续，不用重传。</li>
          <li v-if="desktop">没下完就退出程序的下载，重新点下载、选原来的位置，会接着下。</li>
          <li>服务器上已有相同文件时直接秒传。</li>
          <li>文件经服务器中转并存档；降级模式下改为局域网直传。</li>
        </ul>
      </section>
    </div>
  </aside>
</template>

<style scoped>
.xfer .ibody {
  overflow-y: auto;
}
.is {
  flex: none;
}
.sech .lb .num {
  margin-left: 6px;
  letter-spacing: 0;
  color: var(--ink2);
}
.tql {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.tq {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  width: 100%;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  text-align: left;
  color: inherit;
}
button.tq {
  cursor: pointer;
}
button.tq:hover b {
  text-decoration: underline;
}
.tqb {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.tqb b {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  color: var(--ink);
}
.tqb small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.tqb .prog {
  display: block;
  margin: 4px 0 2px;
}
.tqb small.tx-warn {
  color: var(--warn-tx);
}
.ops {
  display: flex;
  gap: 4px;
  margin-left: -8px;
}
.tips {
  margin: 0;
  padding: 0 0 0 18px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink2);
}
.tips li::marker {
  color: var(--ink4);
}
.empty {
  margin: 0;
  padding: 4px 4px 0;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
</style>
