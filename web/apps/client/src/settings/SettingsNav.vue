<script setup lang="ts">
/**
 * 个人设置的二级栏（原型 Settings 的 .cl）：分组 + 两行分类项 + 搜索设置项；底部退出登录和版本信息。
 * 哪些分类现在有内容、哪些只是留着位置，见 SettingsPane.vue。
 */
import { computed, ref } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import type { IconName } from '../components/icons'

export type SettingsSection = 'profile' | 'password' | 'devices' | 'appear' | 'notify' | 'keys' | 'general' | 'local' | 'about'

interface Item {
  key: SettingsSection
  label: string
  hint: string
  icon: IconName
}

const GROUPS: Array<{ title: string; items: Item[] }> = [
  {
    title: '账号',
    items: [
      { key: 'profile', label: '个人资料', hint: '头像、在线状态、签名、分机', icon: 'user' },
      { key: 'password', label: '修改密码', hint: '定期更换登录密码', icon: 'lock' },
      { key: 'devices', label: '登录设备', hint: '本机、浏览器、手机', icon: 'devices' },
    ],
  },
  {
    title: '使用偏好',
    items: [
      { key: 'appear', label: '外观', hint: '跟随系统、浅色、深色', icon: 'appearance' },
      { key: 'notify', label: '消息通知', hint: '弹窗、提示音、免打扰', icon: 'bell' },
      { key: 'keys', label: '快捷键', hint: '截图、显示主窗口、发送', icon: 'keyboard' },
      { key: 'general', label: '通用', hint: '开机启动、托盘、保存位置', icon: 'sliders' },
    ],
  },
  {
    title: '数据与版本',
    items: [
      { key: 'local', label: '本地数据', hint: '缓存和待补传', icon: 'database' },
      { key: 'about', label: '关于', hint: '版本和服务器', icon: 'info' },
    ],
  },
]

defineProps<{ section: SettingsSection; version: string; connectionLabel: string; /** 连着的服务器；没连上时不写。 */ server?: string }>()
const emit = defineEmits<{ select: [section: SettingsSection]; logout: [] }>()

const query = ref('')

const groups = computed(() => {
  const q = query.value.trim()
  if (!q) return GROUPS
  return GROUPS.map((g) => ({ ...g, items: g.items.filter((i) => `${i.label} ${i.hint}`.includes(q)) })).filter((g) => g.items.length)
})
</script>

<template>
  <section
    class="cl"
    aria-label="设置分类"
  >
    <div class="clh">
      <div class="clt">
        <h1>设置</h1>
      </div>
      <label class="srch">
        <ImIcon
          name="search"
          :size="16"
        />
        <span class="sr">搜索设置</span>
        <input
          v-model="query"
          type="search"
          placeholder="搜索设置项"
        >
      </label>
    </div>
    <nav
      class="cv"
      aria-label="设置分类"
    >
      <template
        v-for="g in groups"
        :key="g.title"
      >
        <span class="cg">{{ g.title }}</span>
        <button
          v-for="item in g.items"
          :key="item.key"
          type="button"
          class="cli sc"
          :aria-current="item.key === section ? 'true' : 'false'"
          @click="emit('select', item.key)"
        >
          <ImIcon
            :name="item.icon"
            :size="20"
          />
          <span class="sct">
            <b>{{ item.label }}</b>
            <small>{{ item.hint }}</small>
          </span>
        </button>
      </template>
      <p
        v-if="!groups.length"
        class="snv-empty"
      >
        没有匹配的设置项
      </p>
    </nav>
    <div class="clf">
      <button
        type="button"
        class="btn btn-d"
        @click="emit('logout')"
      >
        <ImIcon
          name="logout"
          :size="16"
        />
        退出登录
      </button>
      <span class="num">版本 {{ version }} · {{ connectionLabel }}{{ server ? ` ${server}` : '' }}</span>
    </div>
  </section>
</template>

<style scoped>
.cl .cv {
  overflow-y: auto;
}
.cg {
  flex: none;
  padding: 16px 12px 6px;
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
  letter-spacing: 0.08em;
  color: var(--ink3);
}
.cg:first-child {
  padding-top: 4px;
}
button.cli {
  width: 100%;
  text-align: left;
}
.cli.sc {
  height: 60px;
}
.cli[aria-current='false'] {
  background: none;
  border-color: transparent;
  box-shadow: none;
  font-weight: 400;
}
.cli[aria-current='false']::before {
  content: none;
}
.cli[aria-current='true'] > :first-child {
  color: var(--link);
}
.sct {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.sct b {
  font-size: 14px;
  line-height: 22px;
  font-weight: inherit;
  color: var(--ink);
}
.sct small {
  font-size: 12px;
  line-height: 18px;
  font-weight: 400;
  color: var(--ink3);
}
.snv-empty {
  margin: 12px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
.clf {
  flex: none;
  padding: 12px 4px 16px 8px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.clf .btn {
  width: 100%;
}
.clf > span {
  text-align: center;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
