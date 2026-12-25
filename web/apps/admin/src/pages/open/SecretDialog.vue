<script setup lang="ts">
/** 应用凭证、机器人地址这类只在接口响应里出现一次的内容：在这里显示，提示管理员立即保存；关掉就看不到了。 */
import { ref } from 'vue'
import { NoteBar } from '../../components/common'
import MenuIcon from '../../components/MenuIcon.vue'
import { copyText } from '../../copy'

const visible = ref(false)
const title = ref('')
const note = ref('')
const rows = ref<Array<{ label: string; value: string }>>([])

function show(heading: string, text: string, list: Array<{ label: string; value: string }>): void {
  title.value = heading
  note.value = text
  rows.value = list
  visible.value = true
}
defineExpose({ show, visible })
</script>

<template>
  <el-dialog
    v-model="visible"
    class="once"
    :title="title"
    width="560px"
    align-center
    :close-on-click-modal="false"
    :close-on-press-escape="false"
    @closed="rows = []"
  >
    <NoteBar kind="warn">
      {{ note }}
    </NoteBar>
    <dl>
      <template
        v-for="r in rows"
        :key="r.label"
      >
        <dt>{{ r.label }}</dt>
        <dd>
          <code>{{ r.value }}</code>
          <el-button
            size="small"
            :aria-label="`复制 ${r.label}`"
            @click="copyText(r.value, ` ${r.label} `)"
          >
            <MenuIcon
              name="copy"
              :size="14"
            />复制
          </el-button>
        </dd>
      </template>
    </dl>
    <template #footer>
      <el-button
        type="primary"
        @click="visible = false"
      >
        已保存，关闭
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
dl { margin: 16px 0 0; display: grid; gap: 4px; }
dt { font-size: 12px; line-height: 18px; color: var(--ink3); }
dd { margin: 0 0 8px; padding: 8px 8px 8px 12px; display: flex; align-items: flex-start; gap: 12px; border: 1px solid var(--card-ln); border-radius: var(--r-ctl); }
code { flex: 1; min-width: 0; font-family: 'Cascadia Mono', Consolas, monospace; font-size: 13px; line-height: 24px; overflow-wrap: anywhere; user-select: all; }
</style>
