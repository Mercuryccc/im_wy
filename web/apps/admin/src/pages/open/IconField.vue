<script setup lang="ts">
/** 应用图标：选了图片就上传，和“保存”无关。 */
import type { OpenApp } from '@im/protocol'
import { ref } from 'vue'
import { deleteIcon, putIcon } from '../../api/open'
import { reasonOf } from '../../api/http'
import { failResult, okResult } from '../../components/common'
import AppIcon from './AppIcon.vue'

const MAX = 256 * 1024
/** done 收到新图标的地址，去掉时没有；上传途中可能已经换到别的应用，所以不用事件。 */
const props = defineProps<{ app: OpenApp; done: (url?: string) => void }>()
const picker = ref<HTMLInputElement>()
const busy = ref(false)

async function run(action: () => Promise<string | undefined>, done: string): Promise<void> {
  busy.value = true
  try {
    props.done(await action())
    okResult(done)
  } catch (e) {
    failResult(reasonOf(e, { 'body.size_out_of_range': '图片的边长不能超过 2048 像素', 'body.invalid_image': '不是能识别的 PNG 或 JPEG 图片' }))
  } finally {
    busy.value = false
  }
}

function upload(): void {
  const file = picker.value?.files?.[0]
  if (picker.value) picker.value.value = '' // 再选同一个文件也要有反应
  if (!file) return
  if (!['image/png', 'image/jpeg'].includes(file.type)) return failResult('只能用 PNG 或 JPEG 图片')
  if (file.size > MAX) return failResult('图片不能超过 256 KB')
  void run(async () => (await putIcon(props.app.id, file)).icon_url, '图标已更新')
}
const remove = (): Promise<void> => run(async () => void (await deleteIcon(props.app.id)), '图标已去掉，显示名称的第一个字')
</script>

<template>
  <el-form-item label="图标">
    <div class="icon-field">
      <AppIcon
        :name="app.name"
        :url="app.icon_url"
        :size="36"
      />
      <input
        ref="picker"
        type="file"
        accept="image/png,image/jpeg"
        aria-label="选择图标文件"
        hidden
        @change="upload"
      >
      <el-button
        size="small"
        :loading="busy"
        @click="picker?.click()"
      >
        {{ app.icon_url ? '更换图标' : '上传图标' }}
      </el-button>
      <el-button
        v-if="app.icon_url"
        size="small"
        text
        :disabled="busy"
        @click="remove"
      >
        去掉图标
      </el-button>
      <span>PNG 或 JPEG，最大 256 KB，从中间裁成正方形；选好后立即生效</span>
    </div>
  </el-form-item>
</template>

<style scoped>
.icon-field { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.icon-field > .el-button { margin: 0; }
.icon-field > span:last-child { font-size: 12px; line-height: 18px; color: var(--ink3); }
</style>
