<script setup lang="ts">
/**
 * 共享设置：把自己个人空间里的文件夹共享给指定的人，权限为“可查看”或“可编辑”。
 * 名单整体保存（spaces.md）；只能选通讯录里看得到的在职人员，最多 100 人。
 */
import { computed, onMounted, ref } from 'vue'
import { ApiError, plainName, primaryMembership, spaceErrorText } from '@im/core'
import type { OrgContact, SpaceEntry } from '@im/protocol'
import { im } from '../client'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { toast } from '../im/notify'
import { avatarOf, book, bookTick, meId } from '../im/session'
import { closeDialog } from './actions'
import { refresh } from './state'

const MAX = 100

const props = defineProps<{ entry: SpaceEntry }>()

interface Item {
  id: number
  name: string
  perm: string
}

const items = ref<Item[]>([])
const before = ref('')
const keyword = ref('')
const status = ref<'loading' | 'ready' | 'failed'>('loading')
const busy = ref(false)
const problem = ref('')

const snapshot = computed(() => JSON.stringify(items.value.map((i) => [i.id, i.perm]).sort()))
const changed = computed(() => snapshot.value !== before.value)

function deptOf(user: OrgContact): string {
  const m = primaryMembership(user)
  return (m && book.dept(m.dept_id)?.name) ?? ''
}

const hits = computed(() => {
  void bookTick.value
  const taken = new Set(items.value.map((i) => i.id))
  return book
    .search(keyword.value)
    .filter((u) => u.id !== meId.value && !taken.has(u.id) && !u.disabled && !u.limited)
    .slice(0, 8)
})

function add(user: OrgContact): void {
  if (items.value.length >= MAX) {
    problem.value = `最多共享给 ${MAX} 人`
    return
  }
  items.value.push({ id: user.id, name: user.display_name, perm: 'view' })
  keyword.value = ''
  problem.value = ''
}

function drop(id: number): void {
  items.value = items.value.filter((i) => i.id !== id)
  problem.value = ''
}

async function load(): Promise<void> {
  status.value = 'loading'
  try {
    const res = await im.spaces.shares(props.entry.space_id, props.entry.id)
    items.value = res.items.map((s) => ({ id: s.user.id, name: s.user.display_name, perm: s.perm }))
    before.value = snapshot.value
    problem.value = ''
    status.value = 'ready'
  } catch (e) {
    status.value = 'failed'
    problem.value = spaceErrorText(e, '共享名单没有取到')
  }
}

/** 名单里有人停用了或看不到了：点出是谁，移掉后才能保存。 */
function saveProblem(e: unknown): string {
  const ids = e instanceof ApiError ? e.details.user_ids : undefined
  if (!Array.isArray(ids)) return spaceErrorText(e, '没有保存，请重试')
  const who = items.value.filter((i) => ids.includes(i.id)).map((i) => i.name)
  return `不能共享给${who.join('、') || '名单里的部分人'}，请移除后再保存`
}

async function save(): Promise<void> {
  busy.value = true
  problem.value = ''
  try {
    await im.spaces.setShares(props.entry.space_id, props.entry.id, items.value.map((i) => ({ user_id: i.id, perm: i.perm })))
    toast(items.value.length ? `已共享给 ${items.value.length} 人` : '已取消全部共享', 'ok')
    closeDialog()
    refresh()
  } catch (e) {
    problem.value = saveProblem(e)
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <ImDialog
    :title="`共享“${plainName(entry.name)}”`"
    confirm-text="保存"
    :disabled="status !== 'ready' || !changed"
    :busy="busy"
    @cancel="closeDialog"
    @confirm="save"
  >
    <div class="sd">
      <label class="ipt ipw">
        <ImIcon
          name="search"
          :size="16"
        />
        <input
          v-model="keyword"
          type="search"
          placeholder="输入姓名、拼音或工号添加同事"
          aria-label="添加同事"
          :disabled="status !== 'ready'"
        >
      </label>
      <div
        v-if="keyword.trim()"
        class="menu sdm"
      >
        <button
          v-for="u in hits"
          :key="u.id"
          type="button"
          @click="add(u)"
        >
          <ImFace
            :name="u.display_name"
            :size="24"
            :user="{ id: u.id, avatar_ver: u.avatar_ver }"
            aria-hidden="true"
          />{{ u.display_name }}<small class="ell">{{ deptOf(u) }}</small>
        </button>
        <p v-if="!hits.length">
          没有找到可以添加的人
        </p>
      </div>
    </div>
    <div class="sdl">
      <div
        v-for="i in items"
        :key="i.id"
        class="sdr"
      >
        <ImFace
          :name="i.name"
          :size="32"
          :user="{ id: i.id, avatar_ver: avatarOf(i.id) }"
          aria-hidden="true"
        />
        <span class="ell">{{ i.name }}</span>
        <span class="sel">
          <select
            v-model="i.perm"
            class="ipt ipt-sm"
            :aria-label="`${i.name} 的权限`"
          >
            <option value="view">可查看</option>
            <option value="edit">可编辑</option>
          </select>
          <ImIcon
            name="chevron-down"
            :size="16"
          />
        </span>
        <button
          type="button"
          class="ib sm"
          :aria-label="`取消共享给 ${i.name}`"
          title="取消共享"
          @click="drop(i.id)"
        >
          <ImIcon
            name="close"
            :size="16"
          />
        </button>
      </div>
      <div
        v-if="!items.length"
        class="none"
      >
        {{ status === 'loading' ? '正在读取…' : status === 'failed' ? problem : '还没有共享给任何人' }}
        <button
          v-if="status === 'failed'"
          type="button"
          class="btn btn-t btn-sm"
          @click="load()"
        >
          重试
        </button>
      </div>
    </div>
    <span
      v-if="problem && status === 'ready'"
      class="help errt"
      role="alert"
    >{{ problem }}</span>
    <span
      v-else
      class="help"
    >可查看：浏览和下载；可编辑：还能上传、改名、移动和删除。他们上传的文件占用你的空间容量。</span>
  </ImDialog>
</template>

<style scoped>
.sd {
  position: relative;
}
.sdm {
  position: absolute;
  z-index: 1;
  top: 44px;
  left: 0;
  right: 0;
}
.sdm small {
  margin-left: auto;
  color: var(--ink3);
}
.sdm p {
  margin: 0;
  padding: 8px 12px;
  font-size: 13px;
  color: var(--ink3);
}
.sdl {
  height: 260px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}
.sdr {
  flex: none;
  height: 48px;
  display: flex;
  align-items: center;
  gap: 12px;
  color: var(--ink);
}
.sdr > .ell {
  flex: 1;
  min-width: 0;
}
.sel {
  flex: none;
  width: 104px;
}
.sel select {
  width: 100%;
}
.none {
  margin: auto;
  text-align: center;
  font-size: 13px;
  color: var(--ink3);
}
</style>
