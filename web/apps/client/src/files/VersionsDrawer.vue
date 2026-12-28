<script setup lang="ts">
/** 历史版本：最近 20 个，每个都能下载；有写权限的人可以把旧版本恢复为最新版本。 */
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { fileBadge, formatFileSize, plainName, spaceCaps, spaceErrorText } from '@im/core'
import type { SpaceEntry, SpaceVersion } from '@im/protocol'
import { im } from '../client'
import ImIcon from '../components/ImIcon.vue'
import { download, restoreVersion } from './actions'
import { fileTime } from './rows'
import { revision } from './state'

const props = defineProps<{ entry: SpaceEntry }>()
const emit = defineEmits<{ close: [] }>()

const items = ref<SpaceVersion[]>([])
const error = ref('')
const loading = ref(true)
const canWrite = ref(false)
const busy = ref(0)
const badge = fileBadge(props.entry.name, props.entry.file?.mime)

async function load(): Promise<void> {
  try {
    // 列表里的行不带我的权限，和版本一起取
    const [versions, entry] = await Promise.all([
      im.spaces.versions(props.entry.space_id, props.entry.id),
      im.spaces.entry(props.entry.space_id, props.entry.id),
    ])
    items.value = versions.items
    canWrite.value = spaceCaps(entry.my_perm).write
    error.value = ''
  } catch (e) {
    error.value = spaceErrorText(e, '历史版本没有取到')
  } finally {
    loading.value = false
  }
}

async function restore(v: SpaceVersion): Promise<void> {
  busy.value = v.version
  await restoreVersion(props.entry, v.version)
  busy.value = 0
}

function onKey(e: KeyboardEvent): void {
  if (e.key !== 'Escape') return
  e.stopPropagation()
  emit('close')
}

onMounted(() => {
  document.addEventListener('keydown', onKey, true)
  void load()
})
onBeforeUnmount(() => document.removeEventListener('keydown', onKey, true))
watch(revision, () => void load())
</script>

<template>
  <div
    class="scrim"
    @pointerdown.self="emit('close')"
  >
    <aside
      class="drw"
      role="dialog"
      aria-modal="true"
      aria-label="历史版本"
    >
      <div class="drh">
        <h2>历史版本</h2>
        <button
          type="button"
          class="ib"
          aria-label="关闭"
          @click="emit('close')"
        >
          <ImIcon
            name="close"
            :size="20"
          />
        </button>
      </div>
      <div class="drb">
        <div class="vh">
          <span
            class="ft"
            :class="badge.cls || 'oth'"
            aria-hidden="true"
          >{{ badge.label }}</span><b>{{ plainName(entry.name) }}</b>
        </div>
        <p
          v-if="loading"
          class="help"
          role="status"
        >
          正在读取…
        </p>
        <div
          v-else-if="error"
          class="note s-warn"
          role="status"
        >
          <ImIcon
            name="info"
            :size="16"
          /><span>{{ error }}</span>
        </div>
        <ol
          v-else
          class="vl"
        >
          <li
            v-for="v in items"
            :key="v.version"
          >
            <span class="vt">
              <span class="num"><b>第 {{ v.version }} 版</b><span
                v-if="v.current"
                class="tg"
              >当前版本</span></span>
              <small class="num">{{ v.created_by.display_name }} · {{ fileTime(v.created_at) }} · {{ formatFileSize(v.file.size ?? 0) || '0 B' }}<template v-if="v.restored_from"> · 由第 {{ v.restored_from }} 版恢复</template></small>
              <small
                v-if="v.file.name !== entry.name"
                class="ell"
                :title="plainName(v.file.name ?? '')"
              >当时的名称：{{ plainName(v.file.name ?? '') }}</small>
            </span>
            <button
              type="button"
              class="btn btn-sm"
              @click="download(v.file)"
            >
              下载
            </button>
            <button
              v-if="canWrite && !v.current"
              type="button"
              class="btn btn-sm"
              :disabled="busy !== 0"
              @click="restore(v)"
            >
              恢复为最新
            </button>
          </li>
        </ol>
        <p class="help">
          最多保留最近 20 个版本，都计入空间容量。
        </p>
      </div>
    </aside>
  </div>
</template>

<style scoped>
.vh {
  display: flex;
  align-items: center;
  gap: 12px;
}
.vh b {
  min-width: 0;
  font-size: 15px;
  overflow-wrap: anywhere;
}
.help {
  margin: 0;
}
.vl {
  margin: 0;
  padding: 0;
  list-style: none;
  border-top: 1px solid var(--hl);
}
.vl li {
  padding: 12px 0;
  border-bottom: 1px solid var(--hl);
  display: flex;
  align-items: center;
  gap: 8px;
}
.vt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.vt b {
  margin-right: 8px;
  font-weight: 500;
}
.vt small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
