<script setup lang="ts">
/** 成员权限：空间管理员把部门空间、群空间的成员设为只读，或恢复读写；改一个保存一个。 */
import { onMounted, ref, watch } from 'vue'
import { spaceErrorText, staleCursor } from '@im/core'
import type { Space, SpaceMember } from '@im/protocol'
import { im } from '../client'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImDialog from '../components/ImDialog.vue'
import { avatarOf } from '../im/session'
import { closeDialog } from './actions'

const props = defineProps<{ space: Space }>()

const items = ref<SpaceMember[]>([])
const cursor = ref('')
const keyword = ref('')
const loading = ref(true)
const problem = ref('')
/** 最近一次没取到，可以重试。 */
const failed = ref(false)
const saving = ref(0)
let token = 0
/** 列表和 cursor 是按哪个关键词取到的。 */
let asked = ''
let timer: ReturnType<typeof setTimeout> | undefined

async function load(more = false): Promise<void> {
  const mine = ++token
  const kw = keyword.value.trim()
  // 换了关键词、新的第一页还没取到：cursor 是上一个关键词的，接着取会混进不匹配的人
  if (kw !== asked) more = false
  loading.value = true
  try {
    const res = await im.spaces.members(props.space.id, { keyword: kw || undefined, cursor: more ? cursor.value : undefined })
    if (mine !== token) return
    asked = kw
    failed.value = false
    // 列表按权限排：刚改过权限的人会排到后面，再返回一次
    const seen = new Set(more ? items.value.map((m) => m.user.id) : [])
    items.value = more ? [...items.value, ...res.items.filter((m) => !seen.has(m.user.id))] : res.items
    cursor.value = res.next_cursor ?? ''
    problem.value = ''
  } catch (e) {
    if (mine !== token) return
    if (more && staleCursor(e)) return load() // 从第一页重新取
    failed.value = true
    problem.value = spaceErrorText(e, '成员没有取到')
  } finally {
    if (mine === token) loading.value = false
  }
}

async function setPerm(m: SpaceMember, event: Event): Promise<void> {
  const select = event.target as HTMLSelectElement
  saving.value = m.user.id
  try {
    const next = await im.spaces.setMemberPerm(props.space.id, m.user.id, select.value === 'readonly' ? 'readonly' : 'readwrite')
    m.perm = next.perm
    problem.value = ''
  } catch (e) {
    problem.value = spaceErrorText(e, '没有保存，请重试')
  } finally {
    // 没改成时下拉框回到原来的值
    select.value = m.perm
    saving.value = 0
  }
}

watch(keyword, () => {
  clearTimeout(timer)
  timer = setTimeout(() => void load(), 300)
})
onMounted(() => void load())
</script>

<template>
  <ImDialog
    title="成员权限"
    confirm-text="完成"
    cancel-text="关闭"
    @cancel="closeDialog"
    @confirm="closeDialog"
  >
    <label class="ipt ipw">
      <ImIcon
        name="search"
        :size="16"
      />
      <input
        v-model="keyword"
        type="search"
        placeholder="搜索姓名、拼音或工号"
        aria-label="搜索成员"
      >
    </label>
    <div class="ml">
      <div
        v-for="m in items"
        :key="m.user.id"
        class="mr"
      >
        <ImFace
          :name="m.user.display_name"
          :size="32"
          :user="{ id: m.user.id, avatar_ver: avatarOf(m.user.id) }"
          aria-hidden="true"
        />
        <span class="ell">{{ m.user.display_name }}</span>
        <span
          v-if="m.perm === 'admin'"
          class="tg"
        >空间管理员</span>
        <span
          v-else
          class="sel"
        >
          <select
            class="ipt ipt-sm"
            :value="m.perm"
            :disabled="saving !== 0"
            :aria-label="`${m.user.display_name} 的权限`"
            @change="setPerm(m, $event)"
          >
            <option value="readwrite">可编辑</option>
            <option value="readonly">只读</option>
          </select>
          <ImIcon
            name="chevron-down"
            :size="16"
          />
        </span>
      </div>
      <button
        v-if="cursor"
        type="button"
        class="btn btn-t btn-sm"
        :disabled="loading"
        @click="load(true)"
      >
        加载更多
      </button>
      <button
        v-else-if="failed"
        type="button"
        class="btn btn-t btn-sm"
        :disabled="loading"
        @click="load()"
      >
        重试
      </button>
      <p
        v-if="!items.length && !problem"
        class="none"
      >
        {{ loading ? '正在读取…' : '没有找到成员' }}
      </p>
    </div>
    <span
      v-if="problem"
      class="help errt"
      role="alert"
    >{{ problem }}</span>
    <span
      v-else
      class="help"
    >只读成员可以浏览、预览和下载，不能上传、修改和查看回收站。</span>
  </ImDialog>
</template>

<style scoped>
.ml {
  height: 360px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
}
.mr {
  flex: none;
  height: 48px;
  display: flex;
  align-items: center;
  gap: 12px;
  color: var(--ink);
}
.mr > .ell {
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
  font-size: 13px;
  color: var(--ink3);
}
</style>
