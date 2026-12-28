<script setup lang="ts">
/** 个人设置 · 登录设备（原型 Settings）：列出本人登录着的终端，让一台或其他全部下线。打开这一页时取一次。 */
import { computed, onMounted, ref } from 'vue'
import { ApiError } from '@im/core'
import type { AuthDevice, AuthDeviceListResponse } from '@im/protocol'
import { im } from '../client'
import ImDialog from '../components/ImDialog.vue'
import ImIcon from '../components/ImIcon.vue'
import { toast, toastError } from '../im/notify'
import { classOf, className, deviceDetail, deviceName, iconOf, limitText } from './devices'

const data = ref<AuthDeviceListResponse>()
const failed = ref(false)
/** 刚刚在这里下线的：留在原位写明，下次打开就没有了。 */
const gone = ref(new Set<string>())
/** 正在确认的：一台，或其他全部。 */
const asking = ref<AuthDevice | 'others'>()
const busy = ref(false)

async function load(): Promise<void> {
  failed.value = false
  try {
    data.value = await im.devices.list()
    gone.value = new Set() // 设备 ID 不变：下线后又登录了的，重新取到时按登录着的显示
  } catch {
    failed.value = true
  }
}
onMounted(load)

const items = computed(() => data.value?.items ?? [])
const others = computed(() => items.value.filter((d) => !d.current && !gone.value.has(d.id)))
/** 一台都没有登录的类别。 */
const absent = computed(() => (data.value?.limits ?? []).map((l) => l.class).filter((cls) => !items.value.some((d) => classOf(d.platform) === cls)))
const rule = computed(() => (data.value ? limitText(data.value.limits, data.value.on_exceed) : ''))

async function confirm(): Promise<void> {
  const target = asking.value
  if (!target || busy.value) return
  busy.value = true
  const list = target === 'others' ? others.value : [target]
  try {
    if (target === 'others') await im.devices.logoutOthers()
    else await im.devices.logout(target.id)
    toast(`已让其他设备下线：${list.map(deviceName).join('、')}`, 'ok')
    gone.value = new Set([...gone.value, ...list.map((d) => d.id)])
  } catch (e) {
    toastError(e, '没有下线，请重试')
    if (e instanceof ApiError && e.code === 'not_found') void load() // 它自己已经退出了
  } finally {
    busy.value = false
    asking.value = undefined
  }
}
</script>

<template>
  <div
    v-if="!data"
    class="note"
  >
    <ImIcon
      name="info"
      :size="16"
    />
    <span>{{ failed ? '登录设备没有取到。' : '正在读取…' }}</span>
    <button
      v-if="failed"
      type="button"
      class="lk"
      @click="load"
    >
      重试
    </button>
  </div>
  <template v-else>
    <section class="card devs">
      <div
        v-for="d in items"
        :key="d.id"
        class="dev"
        :class="{ off: gone.has(d.id) }"
      >
        <span class="dvi"><ImIcon
          :name="iconOf(classOf(d.platform))"
          :size="20"
        /></span>
        <span class="dvt">
          <b>{{ deviceName(d) }}{{ d.current ? ' · 本机' : '' }}</b>
          <small class="num">{{ deviceDetail(d, gone.has(d.id)) }}</small>
        </span>
        <span
          v-if="d.current"
          class="st s-ok"
        ><i />当前设备</span>
        <span
          v-else-if="gone.has(d.id)"
          class="st s-neu"
        ><i />已下线</span>
        <button
          v-else
          type="button"
          class="btn btn-sm btn-d"
          :aria-label="`下线 ${deviceName(d)}`"
          @click="asking = d"
        >
          下线
        </button>
      </div>
      <div
        v-for="cls in absent"
        :key="cls"
        class="dev off"
      >
        <span class="dvi"><ImIcon
          :name="iconOf(cls)"
          :size="20"
        /></span>
        <span class="dvt"><b>{{ className(cls) }}</b></span>
        <span class="st s-neu"><i />未登录</span>
      </div>
    </section>
    <div class="dvb">
      <button
        v-if="others.length"
        type="button"
        class="btn"
        @click="asking = 'others'"
      >
        <ImIcon
          name="power"
          :size="16"
        />下线其他所有设备
      </button>
      <span class="dvc">{{ rule }}</span>
    </div>
  </template>
  <ImDialog
    v-if="asking"
    :title="asking === 'others' ? '下线其他所有设备' : '让这台设备下线'"
    :body="asking === 'others' ? '除本机外，你登录着的设备都会退出登录，再用时要重新输入密码。' : `「${deviceName(asking)}」会退出登录，再用时要重新输入密码。`"
    confirm-text="下线"
    danger
    :busy="busy"
    :disabled="busy"
    @confirm="confirm"
    @cancel="asking = undefined"
  />
</template>

<style scoped>
.devs {
  padding: 0 20px;
}
.dev {
  min-height: 64px;
  padding: 12px 0;
  display: flex;
  align-items: center;
  gap: 16px;
}
.dev + .dev {
  border-top: 1px solid var(--hl);
}
.dvi {
  flex: none;
  width: 40px;
  height: 40px;
  border-radius: var(--r-ctl);
  background: var(--gs);
  color: var(--ink2);
  display: flex;
  align-items: center;
  justify-content: center;
}
.dvt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  overflow-wrap: anywhere;
}
.dvt b {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  color: var(--ink);
}
.dvt small,
.dvc {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.dev.off .dvi {
  color: var(--ink3);
}
.dev.off b {
  color: var(--ink2);
  font-weight: 400;
}
.dvb {
  display: flex;
  align-items: center;
  gap: 16px;
}
.dvb .btn {
  flex: none;
}
.dvb .btn > :first-child {
  color: var(--ink2);
}
</style>
