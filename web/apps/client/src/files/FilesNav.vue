<script setup lang="ts">
/**
 * 文件库的二级栏（原型 Files 的 .cl）：搜索全部空间、最近使用、我的文件、共享给我、
 * 部门空间、群空间、回收站，底部是正在看的空间的容量。
 */
import { computed } from 'vue'
import { quotaView, spaceCaps, spaceHint } from '@im/core'
import type { Space } from '@im/protocol'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { currentShare, currentSpace, go, loadSpaces, openDir, route, shared, spaces, spacesStatus } from './state'
import { query, queryScope, searching, setQuery } from './search'

const personal = computed(() => spaces.value.find((s) => s.kind === 'personal'))
const groups = computed(() =>
  [
    { label: '部门空间', items: spaces.value.filter((s) => s.kind === 'dept') },
    { label: '群空间', items: spaces.value.filter((s) => s.kind === 'group') },
  ].filter((g) => g.items.length),
)
/** 回收站是按空间分的：打开正在看的空间的，不在某个空间里时打开“我的文件”的。 */
const trashSpace = computed(() => currentSpace.value ?? personal.value)
const quota = computed(() => currentSpace.value && quotaView(currentSpace.value.used_bytes, currentSpace.value.quota_bytes))
const allQuery = computed(() => (queryScope.value === 0 ? query.value : ''))
const inTrash = computed(() => route.value.at === 'trash')

function isCurrent(space: Space | undefined): boolean {
  return !searching.value && !inTrash.value && !!space && currentSpace.value?.id === space.id
}

function isReadonly(space: Space): boolean {
  return space.state !== 'active' || !spaceCaps(space.my_perm).write
}
</script>

<template>
  <section
    class="cl"
    aria-label="文件库导航"
  >
    <div class="clh">
      <div class="clt">
        <h1>文件库</h1>
      </div>
      <label class="srch">
        <ImIcon
          name="search"
          :size="16"
        />
        <span class="sr">搜索全部空间</span>
        <input
          :value="allQuery"
          type="search"
          placeholder="搜索全部空间的文件"
          @input="setQuery(($event.target as HTMLInputElement).value, 0)"
        >
      </label>
    </div>

    <div class="cv">
      <nav
        class="nvs"
        aria-label="我的"
      >
        <button
          type="button"
          class="nv"
          :aria-current="!searching && route.at === 'recent' ? 'true' : undefined"
          @click="go({ at: 'recent' })"
        >
          <ImIcon
            name="history"
            :size="18"
          /><span class="ell">最近使用</span>
        </button>
        <button
          v-if="personal"
          type="button"
          class="nv"
          :aria-current="isCurrent(personal) ? 'true' : undefined"
          @click="openDir(personal.id)"
        >
          <ImIcon
            name="files"
            :size="18"
          /><span class="ell">我的文件</span><small>个人空间</small>
        </button>
        <button
          type="button"
          class="nv"
          :aria-current="!searching && (route.at === 'shared' || currentShare) ? 'true' : undefined"
          @click="go({ at: 'shared' })"
        >
          <ImIcon
            name="share"
            :size="18"
          /><span class="ell">共享给我</span><small
            v-if="shared.length"
            class="num"
          >{{ shared.length }}</small>
        </button>
      </nav>

      <div
        v-if="spacesStatus === 'failed'"
        class="note s-warn nav-note"
      >
        <ImIcon
          name="info"
          :size="16"
        />
        <span>空间列表没有取到。</span>
        <button
          type="button"
          class="btn btn-sm"
          @click="loadSpaces"
        >
          重新读取
        </button>
      </div>
      <template
        v-for="group in groups"
        :key="group.label"
      >
        <span class="lb cvl">{{ group.label }}</span>
        <nav
          class="nvs"
          :aria-label="group.label"
        >
          <button
            v-for="space in group.items"
            :key="space.id"
            type="button"
            class="spc"
            :aria-current="isCurrent(space) ? 'true' : undefined"
            @click="openDir(space.id)"
          >
            <ImFace
              :name="space.name"
              :size="32"
              shape="square"
              aria-hidden="true"
            />
            <span class="spt">
              <b
                class="ell"
                :title="space.name"
              >{{ space.name }}</b>
              <small class="num ell">{{ spaceHint(space) }}</small>
            </span>
            <span
              v-if="isReadonly(space)"
              class="tg"
            >只读</span>
          </button>
        </nav>
      </template>

      <nav
        v-if="trashSpace"
        class="nvs bin"
        aria-label="回收站"
      >
        <button
          type="button"
          class="nv"
          :aria-current="!searching && inTrash ? 'true' : undefined"
          @click="go({ at: 'trash', spaceId: trashSpace.id })"
        >
          <ImIcon
            name="trash"
            :size="18"
          /><span class="ell">回收站</span>
        </button>
      </nav>
    </div>

    <div
      v-if="currentSpace && quota"
      class="qta"
    >
      <div class="qth">
        <b class="ell">{{ currentSpace.kind === 'personal' ? '我的文件' : currentSpace.name }}</b><span class="num">{{ quota.text }}</span>
      </div>
      <div
        class="prog"
        :class="quota.tone"
        role="img"
        :aria-label="`已用 ${quota.text}，${quota.percent}%`"
      >
        <i :style="{ width: `${quota.percent}%` }" />
      </div>
      <small class="num">已用 {{ quota.percent }}% · 空间容量由管理员分配</small>
    </div>
  </section>
</template>

<style scoped>
.cl {
  padding-bottom: 12px;
}
.cv {
  overflow-y: auto;
  padding-bottom: 12px;
}
.cvl {
  padding: 12px 12px 6px;
}
.nvs {
  flex: none;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.nvs.bin {
  margin-top: 12px;
  padding-top: 12px;
  border-top: 1px solid var(--hl);
}
.nav-note {
  flex: none;
  margin: 12px 4px 0;
  align-items: center;
}
.nav-note > svg {
  margin-top: 0;
}
.nav-note > span {
  flex: 1;
}
.nv,
.spc {
  position: relative;
  flex: none;
  width: 100%;
  border: 1px solid transparent;
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
  color: var(--ink);
}
.nv {
  height: 40px;
  padding: 0 12px;
  font-size: 14px;
  line-height: 22px;
}
.nv > svg {
  color: var(--ink3);
}
.nv small {
  margin-left: auto;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.spc {
  height: 52px;
  padding: 0 12px 0 10px;
}
.spt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.spt b {
  font-size: 14px;
  line-height: 20px;
  font-weight: 500;
}
.spt small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.nv:hover,
.spc:hover {
  background: var(--hv);
}
.nv[aria-current='true'],
.spc[aria-current='true'] {
  background: var(--sel);
  border-color: var(--sel-ln);
  box-shadow: var(--sel-sh);
}
.nv[aria-current='true'] {
  font-weight: 500;
}
.nv[aria-current='true']::before,
.spc[aria-current='true']::before {
  content: '';
  position: absolute;
  left: -1px;
  top: 50%;
  width: 3px;
  height: 20px;
  margin-top: -10px;
  border-radius: 0 3px 3px 0;
  background: var(--link);
}
.qta {
  flex: none;
  margin: 0 4px;
  padding: 12px 14px;
  border: 1px solid var(--card-ln);
  border-radius: var(--r-ctl);
  background: var(--card);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.qth {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  font-size: 13px;
  line-height: 20px;
}
.qth b {
  font-weight: 500;
}
.qth span {
  flex: none;
  color: var(--ink2);
}
.qta small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
