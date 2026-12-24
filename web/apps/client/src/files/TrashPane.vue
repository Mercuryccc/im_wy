<script setup lang="ts">
/** 一个空间的回收站：恢复；空间管理员可以彻底删除一项或全部清空。 */
import { computed, ref, watch } from 'vue'
import { spaceCaps, spaceErrorText, spaceTitle, staleCursor } from '@im/core'
import type { Space, SpaceTrashItem } from '@im/protocol'
import { im } from '../client'
import ImIcon from '../components/ImIcon.vue'
import { meId } from '../im/session'
import { dialog, restoreEntry } from './actions'
import { PAGE, takePages } from './pages'
import { daysLeft, entryRow, fileTime } from './rows'
import { openDir, revision } from './state'

const props = defineProps<{ space: Space }>()

const items = ref<SpaceTrashItem[]>([])
const cursor = ref('')
const status = ref<'loading' | 'ready' | 'failed'>('loading')
const error = ref('')
const restoring = ref(0)
let token = 0
/** 正在取的那一次要比已有的多取几条；没有在取时为 undefined。 */
let running: number | undefined

const caps = computed(() => (props.space.state === 'active' ? spaceCaps(props.space.my_perm) : spaceCaps(undefined)))
const title = computed(() => spaceTitle(props.space, meId.value))
const rows = computed(() => items.value.map((t) => ({ ...t, row: entryRow(t.entry) })))

/** more 接着取下一页；否则从第一页重新取，已经翻过页的取够翻到的条数，extra 是再多取几条。 */
async function load(more = false, extra = 0): Promise<void> {
  // 上一次还没回来就作废：它要取的（刷新、下一页）合到这一次里，从第一页重新取
  if (running !== undefined) {
    extra = Math.max(extra, running, more ? PAGE : 0)
    more = false
  }
  running = more ? PAGE : extra
  const mine = ++token
  try {
    const res = more
      ? await im.spaces.trash(props.space.id, { cursor: cursor.value })
      : await takePages(
          () => items.value.length + extra,
          (limit, cursor) => im.spaces.trash(props.space.id, { limit, cursor }),
          (t) => t.entry.id,
          () => mine === token,
        )
    if (!res || mine !== token) return
    items.value = more ? [...items.value, ...res.items] : res.items
    cursor.value = res.next_cursor ?? ''
    status.value = 'ready'
  } catch (e) {
    if (mine === token && more && staleCursor(e)) return load() // 从第一页重新取，连同要看的下一页（running 里记着）
    if (mine !== token || (status.value === 'ready' && items.value.length)) return
    status.value = 'failed'
    error.value = spaceErrorText(e, '回收站没有取到')
  } finally {
    if (mine === token) running = undefined
  }
}

async function restore(item: SpaceTrashItem): Promise<void> {
  restoring.value = item.entry.id
  await restoreEntry(item.entry)
  restoring.value = 0
}

watch([revision, () => caps.value.trash], () => caps.value.trash && void load(), { immediate: true })
</script>

<template>
  <main class="pane">
    <header class="pnh">
      <div class="tt">
        <h2 class="ell">
          回收站
        </h2>
        <p class="ell">
          {{ title }} · 到期的内容自动彻底删除，删除前仍计入空间容量
        </p>
      </div>
      <div class="act">
        <button
          type="button"
          class="btn"
          @click="openDir(space.id)"
        >
          返回{{ title }}
        </button>
        <button
          v-if="caps.manage && items.length"
          type="button"
          class="btn btn-d"
          @click="dialog = { kind: 'empty-trash', space }"
        >
          清空回收站
        </button>
      </div>
    </header>
    <div class="pnb">
      <div
        v-if="!caps.trash || status === 'failed'"
        class="emp"
        role="status"
      >
        <span class="empi"><ImIcon
          name="lock"
          :size="28"
        /></span>
        <b>{{ caps.trash ? error : '你在这个空间只有只读权限，不能查看回收站' }}</b>
        <button
          v-if="caps.trash"
          type="button"
          class="btn"
          @click="load()"
        >
          重试
        </button>
      </div>
      <p
        v-else-if="status === 'loading'"
        class="ld"
        role="status"
      >
        正在读取…
      </p>
      <div
        v-else-if="!items.length"
        class="emp"
      >
        <span class="empi"><ImIcon
          name="trash"
          :size="28"
        /></span>
        <b>回收站是空的</b>
      </div>
      <section
        v-else
        class="card tblw"
        aria-label="回收站里的内容"
      >
        <table class="tbl">
          <thead>
            <tr>
              <th scope="col">
                名称
              </th>
              <th
                scope="col"
                class="w-by"
              >
                删除人
              </th>
              <th
                scope="col"
                class="w-at"
              >
                删除时间
              </th>
              <th
                scope="col"
                class="w-at"
              >
                彻底删除
              </th>
              <th
                scope="col"
                class="w-op"
              >
                操作
              </th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="t in rows"
              :key="t.entry.id"
            >
              <td>
                <span class="nm">
                  <span
                    class="ft"
                    :class="t.row.dir ? 'fd' : t.row.badge.cls"
                    aria-hidden="true"
                  ><ImIcon
                    v-if="t.row.dir"
                    name="folder"
                    :size="16"
                  /><template v-else>{{ t.row.badge.label }}</template></span>
                  <span class="nmt">
                    <b
                      class="ell"
                      :title="t.entry.name"
                    >{{ t.entry.name }}</b>
                    <small class="ell">原位置：{{ [title, t.original_path].filter(Boolean).join(' / ') }}</small>
                  </span>
                </span>
              </td>
              <td class="ell">
                {{ t.deleted_by.display_name }}
              </td>
              <td class="num c-ink2">
                {{ fileTime(t.deleted_at) }}
              </td>
              <td class="num c-ink2">
                {{ daysLeft(t.purge_at) }}
              </td>
              <td>
                <span class="bgrp">
                  <button
                    type="button"
                    class="btn btn-sm"
                    :disabled="restoring !== 0"
                    @click="restore(t)"
                  >恢复</button>
                  <button
                    v-if="caps.manage"
                    type="button"
                    class="btn btn-sm btn-d"
                    @click="dialog = { kind: 'purge', entry: t.entry }"
                  >彻底删除</button>
                </span>
              </td>
            </tr>
          </tbody>
        </table>
        <div
          v-if="cursor"
          class="tfo"
        >
          <button
            type="button"
            class="btn btn-t btn-sm"
            @click="load(true)"
          >
            加载更多
          </button>
        </div>
      </section>
    </div>
  </main>
</template>

<style scoped>
.pnb > * {
  flex: none;
}
.tbl {
  table-layout: fixed;
}
.w-by {
  width: 112px;
}
.w-at {
  width: 136px;
}
.w-op {
  width: 188px;
}
.tbl td {
  height: 60px;
}
.nm {
  display: flex;
  align-items: center;
  gap: 12px;
}
.nmt {
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.nmt b {
  font-weight: 500;
}
.ft.fd {
  background: var(--gs);
  color: var(--ink2);
}
.tfo {
  padding: 8px 20px;
  border-top: 1px solid var(--hl);
  text-align: right;
}
.ld {
  margin: 0;
  padding: 48px 0;
  text-align: center;
  font-size: 13px;
  color: var(--ink3);
}
</style>
