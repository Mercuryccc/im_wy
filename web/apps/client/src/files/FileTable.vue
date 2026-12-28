<script setup lang="ts">
/**
 * 文件表格（原型 Files 的 .ftb）：名称、修改人、修改时间、大小、最后一列（知识库状态或所在位置）。
 * 点文件夹名进入文件夹；点文件选中，双击打开。
 */
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import HighlightText from '../search/HighlightText.vue'
import { avatarOf } from '../im/session'
import type { FileRow } from './rows'

withDefaults(
  defineProps<{
    rows: FileRow[]
    /** 后四列的表头。 */
    heads?: [string, string, string, string]
    /** 最后一列是所在位置（最近、搜索结果）：比知识库状态长，给宽一些。 */
    places?: boolean
    selected?: number
    label?: string
  }>(),
  { heads: () => ['修改人', '修改时间', '大小', 'AI 知识库'], selected: 0, label: '文件列表' },
)

const emit = defineEmits<{ enter: [FileRow]; pick: [FileRow]; open: [FileRow] }>()

function onName(row: FileRow): void {
  if (row.dir) emit('enter', row)
  else emit('pick', row)
}
</script>

<template>
  <section
    class="card tblw ftb"
    :class="{ places }"
    :aria-label="label"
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
            {{ heads[0] }}
          </th>
          <th
            scope="col"
            class="w-at"
          >
            {{ heads[1] }}
          </th>
          <th
            scope="col"
            class="w-sz"
          >
            {{ heads[2] }}
          </th>
          <th
            scope="col"
            class="w-kb"
          >
            {{ heads[3] }}
          </th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="row in rows"
          :key="row.key"
          :aria-selected="row.dir ? undefined : row.entryId === selected"
          @click="!row.dir && emit('pick', row)"
          @dblclick="row.dir ? emit('enter', row) : emit('open', row)"
        >
          <td>
            <div class="nmc">
              <button
                type="button"
                class="nm"
                :title="row.name"
                @click.stop="onName(row)"
              >
                <span
                  class="ft"
                  :class="row.dir ? 'fd' : row.badge.cls"
                  aria-hidden="true"
                ><ImIcon
                  v-if="row.dir"
                  name="folder"
                  :size="16"
                /><template v-else>{{ row.badge.label }}</template></span>
                <span class="nmt">
                  <b class="ell"><HighlightText
                    v-if="row.parts"
                    :parts="row.parts"
                  /><template v-else>{{ row.name }}</template></b>
                  <small
                    v-if="row.snippet"
                    class="ell"
                  ><HighlightText :parts="row.snippet" /></small>
                </span>
              </button>
              <span
                v-if="row.shares"
                class="tg num"
              >已共享给 {{ row.shares }} 人</span>
              <slot
                name="actions"
                :row="row"
              />
            </div>
          </td>
          <td class="w-by">
            <span class="by"><ImFace
              :name="row.by"
              :size="24"
              :user="{ id: row.byId, avatar_ver: avatarOf(row.byId) }"
              aria-hidden="true"
            /><span class="ell">{{ row.by }}</span></span>
          </td>
          <td class="num c-ink2">
            {{ row.at }}
          </td>
          <td
            class="num w-sz"
            :class="row.dir ? 'c-ink3' : 'c-ink2'"
          >
            {{ row.size }}
          </td>
          <td class="c-ink3 num w-kb">
            <span
              v-if="row.last.tone"
              class="st"
              :class="row.last.tone"
            ><i />{{ row.last.text }}</span>
            <span
              v-else
              class="lst ell"
              :title="row.last.text"
            >{{ row.last.text }}</span>
          </td>
        </tr>
      </tbody>
    </table>
    <div class="tfo num">
      <slot name="foot" />
    </div>
  </section>
</template>

<style scoped>
.ftb {
  flex: none;
  container-type: inline-size;
}
.tbl {
  table-layout: fixed;
}
.tbl th:first-child,
.tbl td:first-child {
  padding-left: 20px;
}
.w-by {
  width: 152px;
}
.w-at {
  width: 136px;
}
.w-sz {
  width: 104px;
}
.w-kb {
  width: 184px;
}
@container (min-width: 900px) {
  .places .w-kb {
    width: 296px;
  }
}
.tbl td {
  height: 56px;
}
.tbl tr[aria-selected] {
  cursor: pointer;
}
.nmc,
.nm,
.by {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}
.nm {
  flex: 0 1 auto;
  max-width: 100%;
  padding: 0;
  border: 0;
  background: none;
  color: var(--ink);
  text-align: left;
}
.nmc :deep(.mo) {
  display: none;
}
.tbl tr:hover :deep(.mo),
.tbl tr:focus-within :deep(.mo),
.nmc :deep(.mo[aria-expanded='true']) {
  display: inline-flex;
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
.by {
  gap: 8px;
}
.lst {
  display: block;
}
/* 详情栏打开、窗口又窄的时候：先收起修改人，再收起大小和知识库，名称始终放得下 */
@container (max-width: 760px) {
  .w-by {
    display: none;
  }
}
@container (max-width: 640px) {
  .w-sz,
  .w-kb {
    display: none;
  }
}
.tfo {
  min-height: 44px;
  padding: 0 20px;
  border-top: 1px solid var(--hl);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
