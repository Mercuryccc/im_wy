<script setup lang="ts">
/** 群信息栏里的“群文件”：空间根目录里最近修改的几个文件，点一个在文件库里打开。 */
import { computed, ref, watch } from 'vue'
import type { SpaceEntry } from '@im/protocol'
import { im } from '../client'
import { tier } from '../shell/tier'
import { useGroupSpace } from './group'
import { entryRow } from './rows'
import { go, openDir, revision } from './state'

/** 1K 显示 4 个，2K 显示 6 个（原型 .fr.k2）。 */
const shownCount = computed(() => (tier.value === 'wide' ? 6 : 4))

const props = defineProps<{ convId: number; dept: boolean; owner: boolean }>()
const emit = defineEmits<{ settings: [] }>()

const { space, status } = useGroupSpace(() => props.convId)
const files = ref<SpaceEntry[]>([])
let token = 0

const rows = computed(() => files.value.slice(0, shownCount.value).map((entry) => ({ entry, row: entryRow(entry) })))
const hint = computed(() => {
  if (status.value === 'loading') return '正在读取…'
  if (status.value === 'failed') return '群文件没有取到'
  if (space.value) return '还没有文件'
  if (props.dept) return '部门空间暂时不能访问'
  return props.owner ? '开启群空间后，群成员可以在这里共享文件' : '群主开启群空间后，群文件显示在这里'
})

watch(
  [() => space.value?.id, revision],
  async ([id]) => {
    const mine = ++token
    if (!id) {
      files.value = []
      return
    }
    try {
      // 文件夹排在文件前面，多取一些再挑文件
      const res = await im.spaces.entries(id, { parent_id: 0, sort: 'updated_at', limit: 50 })
      if (mine === token) files.value = res.items.filter((e) => e.kind === 'file').slice(0, 6)
    } catch {
      /* 保留已经显示的 */
    }
  },
  { immediate: true },
)
</script>

<template>
  <section class="card sec is">
    <div class="sech">
      <span class="lb">群文件</span>
      <button
        v-if="space"
        type="button"
        class="lk"
        @click="openDir(space.id)"
      >
        {{ dept ? '打开部门空间' : '打开群空间' }}
      </button>
      <button
        v-else-if="owner && !dept && status === 'ready'"
        type="button"
        class="lk"
        @click="emit('settings')"
      >
        开启群空间
      </button>
    </div>
    <div
      v-if="rows.length"
      class="fl"
    >
      <button
        v-for="{ entry, row } in rows"
        :key="entry.id"
        type="button"
        class="fr"
        :title="entry.name"
        @click="go({ at: 'entry', spaceId: entry.space_id, entryId: entry.id })"
      >
        <span
          class="ft"
          :class="row.badge.cls"
          aria-hidden="true"
        >{{ row.badge.label }}</span>
        <span>
          <b class="ell">{{ entry.name }}</b>
          <small class="ell num">{{ row.size }} · {{ row.by }} · {{ row.at }}</small>
        </span>
      </button>
    </div>
    <p
      v-else
      class="none"
    >
      {{ hint }}
    </p>
  </section>
</template>

<style scoped>
.fl {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.fr {
  width: 100%;
  min-height: 44px;
  padding: 0;
  border: 0;
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
}
.fr > span:last-child {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.fr b {
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  color: var(--ink);
}
.fr:hover b {
  color: var(--link);
}
.fr small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.none {
  margin: 0;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
</style>
