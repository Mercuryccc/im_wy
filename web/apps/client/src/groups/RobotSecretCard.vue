<script setup lang="ts">
/** 添加、重置后得到的地址和签名密钥：只显示这一次，没复制就关掉时先问一句。 */
import { computed, ref } from 'vue'
import ImDialog from '../components/ImDialog.vue'
import ImIcon from '../components/ImIcon.vue'
import { copyText } from '../im/clipboard'
import { toast } from '../im/notify'
import type { RobotSecret } from './robots'

const props = defineProps<{ secret: RobotSecret; unsaved: boolean }>()
const emit = defineEmits<{ done: []; copied: [value: string] }>()

const values = computed(() => [{ label: 'Webhook 地址', value: props.secret.url }, { label: '签名密钥', value: props.secret.key }].filter((x) => x.value))
const leaving = ref(false)

const copied = (value: string | undefined): boolean => !!value && props.secret.copied.includes(value)

async function copy(value: string): Promise<void> {
  if (await copyText(value)) {
    emit('copied', value)
    toast('已复制', 'ok')
  } else toast('没有复制成功，请选中后按 Ctrl+C', 'bad')
}

/** 自己选中按 Ctrl+C：框里显示不全，只选了一段也给完整的。 */
function onCopy(e: ClipboardEvent, value: string): void {
  if (!e.clipboardData) return
  e.preventDefault()
  e.clipboardData.setData('text/plain', value)
  emit('copied', value)
}

function done(): void {
  if (props.unsaved) leaving.value = true
  else emit('done')
}

/** stay：抽屉要问同一句了，先收起这里的，不叠出两个框。 */
defineExpose({ done, stay: () => (leaving.value = false) })
</script>

<template>
  <section
    class="card sec rbx"
  >
    <h3>{{ secret.title }}</h3>
    <div class="note s-warn">
      <ImIcon
        name="warn"
        :size="16"
      />
      <span>只显示这一次，请先复制保存。之后不能再查看，忘记了只能重置。</span>
    </div>
    <div
      v-for="s in values"
      :key="s.label"
      class="fld"
    >
      <span class="flb">{{ s.label }}</span>
      <div class="whk">
        <input
          class="ipt num"
          type="text"
          readonly
          :aria-label="s.label"
          :value="s.value"
          @focus="($event.target as HTMLInputElement).select()"
          @copy="onCopy($event, s.value!)"
        >
        <button
          type="button"
          class="btn"
          @click="copy(s.value!)"
        >
          <ImIcon
            :name="copied(s.value) ? 'check' : 'copy'"
            :size="16"
          />
          {{ copied(s.value) ? '已复制' : '复制' }}
        </button>
      </div>
    </div>
    <div class="adf">
      <span class="help"><ImIcon
        name="lock"
        :size="14"
      />地址只在内网可用；拿到地址的人都能往本群发消息，请不要外传。</span>
      <button
        type="button"
        class="btn btn-p"
        @click="done"
      >
        完成
      </button>
    </div>
  </section>
  <ImDialog
    v-if="leaving"
    title="还没有复制"
    body="关掉以后不能再查看，只能重置一次得到新的。"
    confirm-text="不用复制"
    cancel-text="回去复制"
    danger
    @confirm="emit('done')"
    @cancel="leaving = false"
  />
</template>

<style scoped>
.rbx h3 {
  margin: 0;
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  overflow-wrap: anywhere;
}
.rbx .note {
  align-items: center;
}
.rbx .note > :first-child {
  margin-top: 0;
}
.whk {
  display: flex;
  align-items: center;
  gap: 8px;
}
.whk .ipt {
  flex: 1;
  text-overflow: ellipsis;
  min-width: 0;
  font-size: 13px;
  color: var(--ink2);
  background: var(--fld-dis);
}
.adf {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 12px;
}
.adf .help {
  align-self: stretch;
  display: flex;
  align-items: flex-start;
  gap: 6px;
}
.adf .help svg {
  flex: none;
  margin-top: 2px;
}
</style>
