<script setup lang="ts">
/**
 * 文件库主区（原型 Files）：空间或文件夹的内容、最近使用、共享给我、搜索结果。
 * 有没有写权限以目录列表返回的 my_perm 为准：没有时不显示任何修改入口。
 */
import { computed, ref } from 'vue'
import { countText, formatTotal, plainName, spaceCaps, spaceNote, spaceTitle, previewKind } from '@im/core'
import ImIcon from '../components/ImIcon.vue'
import type { IconName } from '../components/icons'
import { meId, names } from '../im/session'
import EntryMenu from './EntryMenu.vue'
import FileTable from './FileTable.vue'
import SpaceUploadCard from './SpaceUploadCard.vue'
import { dialog, preview } from './actions'
import { crumbs, entryRow, hitRow, recentRow, sharedRow, type FileRow } from './rows'
import { query, queryScope, result, searchMore, searching, setQuery } from './search'
import {
  currentShare,
  currentSpace,
  detail,
  go,
  listing,
  loadMore,
  loadingMore,
  openDir,
  recent,
  recentStatus,
  refresh,
  route,
  select,
  shared,
  sharedStatus,
  sort,
  type SortKey,
  spaces,
} from './state'
import { spaceName } from './space-names'
import { spaceUploads, uploadTo } from './uploads'

const SORTS: Array<{ value: SortKey; label: string }> = [
  { value: 'updated_at', label: '按修改时间' },
  { value: 'name', label: '按名称' },
  { value: 'size', label: '按大小' },
]

const spaceId = computed(() => ('spaceId' in route.value ? route.value.spaceId : 0))
const inDir = computed(() => route.value.at === 'dir')

const rootName = computed(() => {
  if (currentSpace.value) return spaceTitle(currentSpace.value, meId.value)
  return inDir.value ? '共享给我' : ''
})

const head = computed<{ title: string; note: string }>(() => {
  if (searching.value && queryScope.value === 0) return { title: '搜索全部空间', note: '搜文件名和正文，只列出你能打开的文件' }
  if (route.value.at === 'recent') return { title: '最近使用', note: '你能打开的文件里最近修改的' }
  if (route.value.at === 'shared') return { title: '共享给我', note: '同事把个人空间里的文件夹共享给你' }
  if (currentSpace.value) return { title: rootName.value, note: spaceNote(currentSpace.value) }
  const share = currentShare.value
  if (share) {
    return { title: plainName(share.entry.name), note: `${share.owner.display_name} 共享给你 · ${share.perm === 'edit' ? '可以上传和编辑' : '只能浏览和下载'}` }
  }
  return { title: '文件库', note: '' }
})

/** 当前目录里能不能修改：以目录返回的权限为准，搜索结果和汇总列表里不修改。 */
const canWrite = computed(() => inDir.value && !searching.value && listing.value.status === 'ready' && spaceCaps(listing.value.perm).write)
/** 部门空间、群空间的空间管理员可以设置只读成员。 */
const canManage = computed(() => canWrite.value && currentSpace.value?.kind !== 'personal' && spaceCaps(currentSpace.value?.my_perm).manage)
const dirId = computed(() => (route.value.at === 'dir' ? route.value.dirId : 0))
const picker = ref<HTMLInputElement>()

function onPicked(): void {
  const files = [...(picker.value?.files ?? [])]
  if (picker.value) picker.value.value = ''
  if (files.length) void uploadTo(spaceId.value, dirId.value, files)
}

const trail = computed(() => crumbs(listing.value.path?.map((p) => ({ ...p, name: plainName(p.name) }))))

/** 搜索结果里只有空间的编号，名称从列表里找；没有的是别人共享的。 */
function listedName(id: number): string | undefined {
  const space = spaces.value.find((s) => s.id === id)
  return space && spaceTitle(space, meId.value)
}

const rows = computed<FileRow[]>(() => {
  if (searching.value) return result.value.items.map((h) => hitRow(h, names.value.nameOf, listedName))
  if (route.value.at === 'recent') return recent.value.map((r) => recentRow({ ...r, space_name: spaceName(r.entry.space_id, r.space_name) }))
  if (route.value.at === 'shared') return shared.value.map(sharedRow)
  return listing.value.items.map(entryRow)
})

/** 最后一列是所在位置：最近、搜索结果。 */
const places = computed(() => searching.value || route.value.at === 'recent')

const heads = computed<[string, string, string, string]>(() => {
  if (!searching.value && route.value.at === 'shared') return ['共享人', '共享时间', '权限', '内容']
  return ['修改人', '修改时间', '大小', places.value ? '位置' : 'AI 知识库']
})

const status = computed(() => {
  if (searching.value) return result.value.status === 'idle' ? 'loading' : result.value.status
  if (route.value.at === 'recent') return recentStatus.value
  if (route.value.at === 'shared') return sharedStatus.value
  return listing.value.status
})

const failure = computed(() => {
  if (searching.value) return result.value.error
  return listing.value.error && spaceId.value ? listing.value.error : '文件列表没有取到'
})
/** 没有权限、已经删除的，重试也没有用。 */
const gone = computed(() => !searching.value && failure.value.startsWith('无权访问'))

const empty = computed<{ icon: IconName; title: string; text: string }>(() => {
  if (searching.value) return { icon: 'search', title: '没有找到文件', text: '换个关键词试试；回收站里的文件搜不到' }
  if (route.value.at === 'recent') return { icon: 'history', title: '还没有文件', text: '你能打开的文件有修改后会列在这里' }
  if (route.value.at === 'shared') return { icon: 'share', title: '还没有人共享文件夹给你', text: '同事共享个人空间里的文件夹后会列在这里' }
  return { icon: 'folder', title: '这里还没有文件', text: canWrite.value ? '点右上角的“上传”放第一个文件' : '' }
})

const foot = computed(() => {
  if (searching.value) return `找到 ${formatTotal(result.value.total, result.value.capped)} 个文件`
  if (route.value.at === 'recent') return `最近修改的 ${rows.value.length} 个文件`
  if (route.value.at === 'shared') return `${rows.value.length} 个文件夹`
  return countText(listing.value.dirCount, listing.value.fileCount)
})

const more = computed(() => (searching.value ? result.value.cursor !== '' : inDir.value && listing.value.cursor !== ''))

function pick(row: FileRow): void {
  void select(row.spaceId, row.entryId, row.entry)
}

/** 双击文件：能在线看的直接预览。 */
function openFile(row: FileRow): void {
  if (row.entry && previewKind(row.entry.name) !== 'none') preview(row.entry)
}

function loadNext(): void {
  if (searching.value) searchMore()
  else void loadMore()
}
</script>

<template>
  <main class="pane">
    <header class="pnh">
      <div class="tt">
        <h2 class="ell">
          {{ head.title }}
        </h2>
        <p
          v-if="head.note"
          class="ell"
        >
          {{ head.note }}
        </p>
      </div>
      <div class="act">
        <button
          v-if="canManage && currentSpace"
          type="button"
          class="btn"
          @click="dialog = { kind: 'members', space: currentSpace }"
        >
          <ImIcon
            name="contacts"
            :size="16"
          />成员权限
        </button>
        <template v-if="canWrite">
          <button
            type="button"
            class="btn"
            @click="dialog = { kind: 'mkdir', spaceId, parentId: dirId }"
          >
            <ImIcon
              name="folder"
              :size="16"
            />新建文件夹
          </button>
          <button
            type="button"
            class="btn btn-p"
            @click="picker?.click()"
          >
            <ImIcon
              name="upload"
              :size="16"
            />上传
          </button>
          <input
            ref="picker"
            type="file"
            multiple
            hidden
            aria-hidden="true"
            tabindex="-1"
            @change="onPicked"
          >
        </template>
      </div>
    </header>

    <div class="pnb">
      <div
        v-if="inDir && !(searching && queryScope === 0)"
        class="tlb"
      >
        <nav
          class="crumb"
          aria-label="位置"
        >
          <span
            v-if="currentSpace && !listing.path.length"
            aria-current="location"
          >{{ rootName }}</span>
          <button
            v-else
            type="button"
            class="cb"
            :title="rootName"
            @click="currentSpace ? openDir(spaceId) : go({ at: 'shared' })"
          >
            {{ rootName }}
          </button>
          <template v-if="trail.hidden.length">
            <ImIcon
              name="chevron-right"
              :size="14"
            />
            <button
              type="button"
              class="cb"
              :title="trail.hidden.map((p) => p.name).join(' / ')"
              @click="openDir(spaceId, trail.hidden[trail.hidden.length - 1]!.id)"
            >
              …
            </button>
          </template>
          <template
            v-for="(item, i) in trail.shown"
            :key="item.id"
          >
            <ImIcon
              name="chevron-right"
              :size="14"
            />
            <span
              v-if="i === trail.shown.length - 1"
              class="ell"
              aria-current="location"
              :title="item.name"
            >{{ item.name }}</span>
            <button
              v-else
              type="button"
              class="cb ell"
              :title="item.name"
              @click="openDir(spaceId, item.id)"
            >
              {{ item.name }}
            </button>
          </template>
        </nav>
        <span class="fill" />
        <label class="srch fs">
          <ImIcon
            name="search"
            :size="16"
          />
          <span class="sr">搜索这个空间</span>
          <input
            :value="queryScope === spaceId ? query : ''"
            type="search"
            placeholder="搜索文件名和正文内容"
            @input="setQuery(($event.target as HTMLInputElement).value, spaceId)"
          >
        </label>
        <span class="sel">
          <select
            v-model="sort"
            class="ipt ipt-sm"
            aria-label="排序"
            :disabled="searching"
          >
            <option
              v-for="s in SORTS"
              :key="s.value"
              :value="s.value"
            >{{ s.label }}</option>
          </select>
          <ImIcon
            name="chevron-down"
            :size="16"
          />
        </span>
      </div>

      <p
        v-if="status === 'loading'"
        class="ld"
        role="status"
      >
        {{ searching ? '正在搜索…' : '正在读取…' }}
      </p>
      <div
        v-else-if="status === 'failed'"
        class="emp"
        role="status"
      >
        <span class="empi"><ImIcon
          :name="gone ? 'lock' : 'info'"
          :size="28"
        /></span>
        <b>{{ failure }}</b>
        <button
          v-if="!gone && !searching"
          type="button"
          class="btn"
          @click="refresh(false)"
        >
          重试
        </button>
      </div>
      <div
        v-else-if="!rows.length"
        class="emp"
      >
        <span class="empi"><ImIcon
          :name="empty.icon"
          :size="28"
        /></span>
        <b>{{ empty.title }}</b>
        <p v-if="empty.text">
          {{ empty.text }}
        </p>
      </div>
      <FileTable
        v-else
        :rows="rows"
        :heads="heads"
        :places="places"
        :selected="detail?.entryId"
        @enter="openDir($event.spaceId, $event.entryId)"
        @pick="pick"
        @open="openFile"
      >
        <template #actions="{ row }">
          <EntryMenu
            v-if="row.entry && inDir && !searching"
            :entry="row.entry"
            :perm="listing.perm"
            hover
          />
        </template>
        <template #foot>
          <span>{{ foot }}</span>
          <span v-if="route.at !== 'shared' || searching">点文件名查看详情，双击打开</span>
          <button
            v-if="more"
            type="button"
            class="btn btn-t btn-sm"
            :disabled="loadingMore"
            @click="loadNext"
          >
            加载更多
          </button>
        </template>
      </FileTable>

      <SpaceUploadCard
        v-for="u in spaceUploads"
        :key="u.snapshot.id"
        :upload="u"
      />
    </div>
  </main>
</template>

<style scoped>
.pnb > * {
  flex: none;
}
.act .btn:not(.btn-p) svg {
  color: var(--ink3);
}
.tlb {
  display: flex;
  align-items: center;
  gap: 8px;
}
.tlb .crumb {
  flex: 0 1 auto;
  min-width: 0;
  font-size: 14px;
  line-height: 22px;
}
.cb {
  min-width: 28px;
  flex: 0 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  margin: -3px 0;
  padding: 3px 0;
  border: 0;
  background: none;
  color: var(--ink3);
}
.cb:hover {
  color: var(--link);
}
.fill {
  flex: 1;
}
.srch.fs {
  /* 路径先占够，剩下的给搜索框（160–320）；还放不下才截断路径 */
  flex: 1000 1 0;
  min-width: 160px;
  max-width: 320px;
  height: 32px;
}
.tlb .sel {
  flex: none;
  width: 136px;
}
.tlb .sel select {
  width: 100%;
}
.ld {
  margin: 0;
  padding: 48px 0;
  text-align: center;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink3);
}
</style>
