<script setup lang="ts">
/**
 * 下载页 /download（安装包、自动更新与下载页），不用登录：根证书和导入说明、各端安装包、接入文档。
 * 原型没有单独画这一页，用登录页同一套外框；没发布的端、没有的文档不显示。
 */
import { computed, onMounted, ref } from 'vue'
import { ApiError, formatFileSize, type ImClient } from '@im/core'
import type { ClientDownloadsResponse, ClientPackage } from '@im/protocol'
import ImIcon from '../components/ImIcon.vue'
import type { IconName } from '../components/icons'
import { copyText } from '../im/clipboard'
import AuthFrame from './AuthFrame.vue'
import { serverHost, serverUrlOf } from './server'

const props = defineProps<{ client: ImClient }>()

const STEPS = [
  { title: '装客户端', text: 'Windows 安装包会一起装好根证书；安装时需要管理员权限' },
  { title: '只用浏览器', text: '先下载并导入根证书，再打开本页的网址，浏览器不再提示不安全' },
  { title: '用工号登录', text: '没有账号的先在登录页自助注册，审核通过后登录' },
]
const IMPORT = ['双击下载好的 root.crt，点“安装证书”。', '选“本地计算机”，点“下一步”，系统询问时点“是”。', '选“将所有的证书都放入下列存储”，点“浏览”，选“受信任的根证书颁发机构”。', '点“下一步”“完成”，关掉浏览器重新打开。']
const ICONS: Record<string, IconName> = { windows: 'desktop', android: 'phone', harmony: 'phone' }

const data = ref<ClientDownloadsResponse>()
const error = ref('')
const copied = ref('')
const host = computed(() => serverHost(props.client))

async function load(): Promise<void> {
  error.value = ''
  try {
    data.value = await props.client.rest.get<ClientDownloadsResponse>('/client/downloads')
  } catch (e) {
    error.value = e instanceof ApiError ? e.msg : '连不上服务器，请确认内网连接后重试'
  }
}
onMounted(load)

/** 证书和说明页在 80 端口和 HTTPS 上都有。从 HTTPS 页面下载 http 地址的文件会被浏览器拦下，所以换成本页的来源。 */
function here(url: string | undefined): string {
  if (!url) return ''
  return location.protocol === 'https:' ? new URL(new URL(url, location.href).pathname, location.href).href : url
}
const certUrl = computed(() => here(data.value?.root_ca?.cert_url))
const guideUrl = computed(() => here(data.value?.root_ca?.guide_url))

/** 主体里只有名称对用的人有意义：“CN=内网根证书”写成“内网根证书”。 */
const subject = computed(() => {
  const all = data.value?.root_ca.subject ?? ''
  return /(?:^|,)CN=([^,]+)/.exec(all)?.[1] ?? all
})

const day = (iso: string): string => {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : `${d.getFullYear()} 年 ${d.getMonth() + 1} 月 ${d.getDate()} 日`
}
const about = (p: ClientPackage): string =>
  [`版本 ${p.version}`, p.min_os && `支持 ${p.min_os}`, p.size > 0 && formatFileSize(p.size), day(p.pub_date) && `${day(p.pub_date)}发布`].filter(Boolean).join(' · ')

async function copy(text: string): Promise<void> {
  copied.value = (await copyText(text)) ? text : ''
}
</script>

<template>
  <AuthFrame
    :client="client"
    title="下载客户端和根证书"
    desc="全部文件都从本单位的服务器下载，不经过公网。"
  >
    <template #hero>
      <ol class="steps">
        <li
          v-for="(s, i) in STEPS"
          :key="s.title"
        >
          <span class="no num">{{ i + 1 }}</span>
          <span><b>{{ s.title }}</b><span>{{ s.text }}</span></span>
        </li>
      </ol>
    </template>
    <template #back>
      <a
        class="btn btn-t btn-sm"
        href="/"
      ><ImIcon
        name="arrow-left"
        :size="14"
      />去登录</a>
    </template>

    <div class="dl">
      <div class="dlh">
        <h2>下载</h2>
        <p>{{ host ? `服务器 ${host}` : '本单位服务器' }}</p>
      </div>
      <div
        v-if="error"
        class="note s-bad err"
        role="alert"
      >
        <ImIcon
          name="warn"
          :size="16"
        /><span>{{ error }}</span>
        <button
          type="button"
          class="btn btn-sm again"
          @click="load"
        >
          重试
        </button>
      </div>
      <p
        v-else-if="!data"
        class="wait"
        role="status"
      >
        正在读取…
      </p>
      <template v-else>
        <section aria-labelledby="dl-app">
          <h3 id="dl-app">
            客户端
          </h3>
          <p
            v-if="!data.packages.length"
            class="wait"
          >
            还没有发布安装包。可以先用浏览器登录。
          </p>
          <div
            v-for="p in data.packages"
            :key="p.platform"
            class="card it"
            :data-test="`pkg-${p.platform}`"
          >
            <span class="ic"><ImIcon :name="ICONS[p.platform] ?? 'archive'" /></span>
            <div class="tx">
              <b>{{ p.name }}</b>
              <span class="num">{{ about(p) }}</span>
              <span
                v-if="p.sha256"
                class="sum"
              >SHA-256 <code>{{ p.sha256 }}</code></span>
            </div>
            <a
              class="btn btn-p"
              :href="serverUrlOf(client, p.url)"
              :download="p.file_name"
            ><ImIcon
              name="download"
              :size="16"
            />下载</a>
          </div>
        </section>

        <section
          v-if="certUrl"
          aria-labelledby="dl-ca"
        >
          <h3 id="dl-ca">
            根证书
          </h3>
          <div class="card ca">
            <div class="it">
              <span class="ic"><ImIcon name="shield-check" /></span>
              <div class="tx">
                <b>内网根证书</b>
                <span>{{ subject }}</span>
                <span class="num">{{ day(data.root_ca.not_after) }}到期</span>
              </div>
              <a
                class="btn"
                :href="certUrl"
                download="root.crt"
              ><ImIcon
                name="download"
                :size="16"
              />下载</a>
            </div>
            <div class="fp">
              <span class="lb">SHA-256 指纹</span>
              <button
                type="button"
                class="btn btn-t btn-sm"
                @click="copy(data.root_ca.sha256_fingerprint)"
              >
                <ImIcon
                  :name="copied ? 'check' : 'copy'"
                  :size="14"
                />{{ copied ? '已复制' : '复制' }}
              </button>
              <!-- 一行放不下时在冒号后面换行，不把一个字节拆开 -->
              <code><template
                v-for="(b, i) in data.root_ca.sha256_fingerprint.split(':')"
                :key="i"
              ><template v-if="i">:<wbr></template>{{ b }}</template></code>
              <span class="c-ink3">导入前先算一遍下载好的文件的指纹，要和信息技术部门公布的一致，不要只和本页比；不一致时不要导入。<a
                v-if="guideUrl"
                :href="guideUrl"
                target="_blank"
                rel="noopener"
              >怎么核对指纹</a></span>
            </div>
            <ol class="how">
              <li
                v-for="t in IMPORT"
                :key="t"
              >
                {{ t }}
              </li>
            </ol>
          </div>
        </section>

        <section
          v-if="data.docs.length"
          aria-labelledby="dl-doc"
        >
          <h3 id="dl-doc">
            接入文档
          </h3>
          <a
            v-for="d in data.docs"
            :key="d.url"
            class="card it lk"
            :href="serverUrlOf(client, d.url)"
          >
            <span class="ic"><ImIcon name="link" /></span>
            <span class="tx"><b>{{ d.title }}</b><span v-if="d.desc">{{ d.desc }}</span></span>
            <ImIcon
              name="download"
              :size="16"
            />
          </a>
        </section>
      </template>
    </div>
  </AuthFrame>
</template>

<style scoped>
.note.err { align-items: center; }
.note.err > svg { margin-top: 0; }
.steps, .how { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; }
.steps { gap: 20px; }
.steps li { display: flex; gap: 16px; }
.steps li > span:last-child { display: flex; flex-direction: column; }
.steps b { font-size: 15px; line-height: 22px; font-weight: 500; }
.steps li > span > span { font-size: 13px; line-height: 20px; color: var(--ink3); }
.no { flex: none; width: 28px; height: 28px; border-radius: 50%; background: var(--card); box-shadow: 0 0 0 1px var(--card-ln); display: flex; align-items: center; justify-content: center; font-size: 13px; font-weight: 500; color: var(--ink2); }
.dl { width: 640px; max-width: 100%; display: flex; flex-direction: column; gap: 24px; }
.dlh h2 { margin: 0; font-size: 22px; line-height: 30px; font-weight: 700; letter-spacing: .02em; }
.dlh p, .wait { margin: 4px 0 0; font-size: 13px; line-height: 20px; color: var(--ink3); }
section { display: flex; flex-direction: column; gap: 12px; }
h3 { margin: 0; font-size: 15px; line-height: 22px; font-weight: 700; }
.it { display: flex; align-items: center; gap: 16px; }
.card.it, .ca { padding: 16px; }
.ic { flex: none; width: 40px; height: 40px; border-radius: 12px; background: var(--gs); color: var(--ink2); display: flex; align-items: center; justify-content: center; }
.tx { flex: 1; min-width: 0; display: flex; flex-direction: column; font-size: 13px; line-height: 20px; color: var(--ink3); }
.tx b { font-size: 14px; line-height: 22px; font-weight: 500; color: var(--ink); }
.tx > * { overflow-wrap: anywhere; }
code { font-family: Consolas, 'Cascadia Mono', 'Courier New', monospace; font-size: 12px; line-height: 18px; overflow-wrap: anywhere; }
.sum { font-size: 12px; line-height: 18px; }
.ca { display: flex; flex-direction: column; gap: 16px; }
.fp { padding: 12px; border-radius: var(--r-ctl); background: var(--gs); display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 4px 8px; font-size: 12px; line-height: 18px; }
.fp code, .fp .c-ink3 { flex: 0 0 100%; }
.fp code { overflow-wrap: normal; }
.how { gap: 6px; font-size: 13px; line-height: 20px; color: var(--ink2); counter-reset: n; }
.how li { display: flex; gap: 8px; }
.how li::before { counter-increment: n; content: counter(n) '.'; flex: none; color: var(--ink3); }
.lk { color: inherit; text-decoration: none; }
.lk:hover { background: var(--row-hv); }
.again { margin-left: auto; }
/* 手机上打开（下载手机安装包）：按钮换到下一行 */
@media (max-width: 600px) {
  .it:not(.lk) { flex-wrap: wrap; }
  .it:not(.lk) .tx { flex-basis: calc(100% - 56px); }
  .it:not(.lk) .btn { width: 100%; }
}
</style>
