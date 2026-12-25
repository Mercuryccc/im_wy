<script setup lang="ts">
/**
 * 筛选用的可查找下拉（原型 Search 的「会话」「发送人」）：外框是 .sel 里的按钮，点开是浮层里的选项列表，
 * 第一项固定是“全部”。带搜索框时焦点留在输入框里，↑ ↓ 选、Enter 定；不带时焦点在选项上移动。
 * 只负责显示和抛出事件：选项由 source 给出（“搜索框里的词 → 选项”），选了谁由容器记着。
 */
import { computed, ref, useId, watch } from 'vue'
import ImIcon from '../components/ImIcon.vue'
import ImPop from '../components/ImPop.vue'

export interface PickOption {
  id: number
  label: string
  /** 第二行：部门、职务、人数等。 */
  hint?: string
}

const props = withDefaults(
  defineProps<{
    /** 下拉的名字（无障碍）：会话、发送人。 */
    label: string
    /** 选中的 ID；undefined 或 0 表示“全部”。 */
    modelValue?: number
    allText: string
    /** 选中的不在选项里时写什么；不给就写“全部”。 */
    selectedText?: string
    /** 按搜索框里的词给出选项；没有搜索框时给全部。 */
    source: (query: string) => PickOption[]
    /** 显示搜索框（选项多，或要从通讯录里找人）。 */
    searchable?: boolean
    searchPlaceholder?: string
    /** 带搜索框、搜索框为空又没有选项时的提示。 */
    emptyHint?: string
    disabled?: boolean
  }>(),
  { modelValue: undefined, selectedText: undefined, searchable: false, searchPlaceholder: '搜索', emptyHint: undefined, disabled: false },
)
const emit = defineEmits<{ 'update:modelValue': [id: number | undefined] }>()

/** “全部”那一项的 ID。 */
const ALL = 0

const open = ref(false)
const query = ref('')
/** 键盘停在的选项（rows 里的序号）。 */
const active = ref(0)
/** 选中的那一项：搜索框里的词变了以后它可能不在列表里，名字从这里取。 */
const picked = ref<PickOption | undefined>()
const trigger = ref<HTMLElement>()
const list = ref<HTMLElement>()
const listId = useId()

const options = computed(() => props.source(props.searchable ? query.value : ''))
const rows = computed<PickOption[]>(() => [{ id: ALL, label: props.allText }, ...options.value])
const selectedId = computed(() => props.modelValue ?? 0)
/** 键盘停住的选项的 ID：输入框用 aria-activedescendant 指着它。 */
const activeDescendant = computed(() => {
  const row = rows.value[active.value]
  return row ? `${listId}-${row.id}` : undefined
})
const selectedLabel = computed(() =>
  picked.value?.id === selectedId.value ? picked.value.label : (rows.value.find((o) => o.id === selectedId.value)?.label ?? props.selectedText ?? props.allText),
)

watch(
  () => query.value,
  () => (active.value = 0),
)
// 带搜索框时焦点在输入框里：用 aria-activedescendant 指着停住的选项，并让它留在视野内
watch(active, (index) => list.value?.children[index]?.scrollIntoView({ block: 'nearest' }))

function toggle(): void {
  open.value = !open.value
  if (open.value) active.value = Math.max(0, rows.value.findIndex((o) => o.id === selectedId.value))
}

function close(): void {
  // 点外面、按 Esc 关掉时焦点还在浮层里：交还给外框按钮
  const hadFocus = !!list.value?.parentElement?.contains(document.activeElement)
  open.value = false
  query.value = ''
  if (hadFocus) trigger.value?.focus()
}

function pick(option: PickOption): void {
  picked.value = option.id === ALL ? undefined : option
  emit('update:modelValue', option.id === ALL ? undefined : option.id)
  close()
  trigger.value?.focus()
}

function onInputKey(e: KeyboardEvent): void {
  const last = rows.value.length - 1
  if (e.key === 'ArrowDown') {
    e.preventDefault()
    active.value = Math.min(last, active.value + 1)
  } else if (e.key === 'ArrowUp') {
    e.preventDefault()
    active.value = Math.max(0, active.value - 1)
  } else if (e.key === 'Enter') {
    // 输入法选字时的 Enter 不算
    if (e.isComposing) return
    e.preventDefault()
    const option = rows.value[active.value]
    if (option) pick(option)
  }
}

/** 不带搜索框时焦点在选项上：↑ ↓ 在选项之间移动，Enter、空格由按钮自己触发。 */
function onOptionKey(e: KeyboardEvent, index: number): void {
  if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
  e.preventDefault()
  const next = index + (e.key === 'ArrowDown' ? 1 : -1)
  if (next < 0 || next >= rows.value.length) return
  active.value = next
  list.value?.querySelectorAll<HTMLElement>('[role=option]')[next]?.focus()
}
</script>

<template>
  <ImPop
    :open="open && !disabled"
    placement="bottom-start"
    :label="label"
    focus-on-open
    @close="close"
  >
    <template #trigger>
      <span class="sel">
        <button
          ref="trigger"
          type="button"
          class="ipt ipt-sm"
          aria-haspopup="listbox"
          :aria-expanded="open && !disabled"
          :aria-label="label"
          :disabled="disabled"
          @click="toggle"
        >
          <span>{{ selectedLabel }}</span>
        </button>
        <ImIcon
          name="chevron-down"
          :size="16"
        />
      </span>
    </template>

    <div class="fp-panel">
      <label
        v-if="searchable"
        class="fp-search"
      >
        <ImIcon
          name="search"
          :size="14"
        />
        <span class="sr">{{ label }}</span>
        <input
          v-model="query"
          type="text"
          role="combobox"
          :aria-expanded="open && !disabled"
          :aria-controls="listId"
          aria-autocomplete="list"
          :aria-activedescendant="activeDescendant"
          :placeholder="searchPlaceholder"
          autocomplete="off"
          @keydown="onInputKey"
        >
      </label>
      <div
        :id="listId"
        ref="list"
        class="fp-list"
        role="listbox"
        :aria-label="label"
      >
        <button
          v-for="(option, i) in rows"
          :id="`${listId}-${option.id}`"
          :key="option.id"
          type="button"
          role="option"
          :aria-selected="option.id === selectedId"
          :class="{ hv: searchable && i === active }"
          :tabindex="searchable ? -1 : 0"
          @mousedown.prevent
          @mousemove="active = i"
          @click="pick(option)"
          @keydown="onOptionKey($event, i)"
        >
          <span>{{ option.label }}</span>
          <small
            v-if="option.hint"
            class="num"
          >{{ option.hint }}</small>
          <ImIcon
            v-if="option.id === selectedId"
            name="check"
            :size="14"
          />
        </button>
        <p
          v-if="searchable && !options.length"
          class="fp-hint"
        >
          {{ query.trim() ? `没有匹配“${query.trim()}”的选项` : emptyHint }}
        </p>
      </div>
    </div>
  </ImPop>
</template>

<style scoped>
/* 外框同原型的 .sel select：宽度随文字，最窄 120；名字太长时省略 */
.sel,
.sel > button {
  min-width: 120px;
  max-width: 280px;
}
.sel > button {
  width: auto;
  display: flex;
  align-items: center;
}
.sel > button > span {
  display: block;
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.fp-panel {
  width: 280px;
  padding: 4px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.fp-search {
  height: 32px;
  padding: 0 8px 0 10px;
  border-radius: var(--r-ctl-sm);
  background: var(--gs);
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--ink3);
}
.fp-search input {
  flex: 1;
  min-width: 0;
  border: 0;
  background: none;
  outline: none;
  font-size: 13px;
  color: var(--ink);
}
.fp-search input::placeholder {
  color: var(--ink3);
}
.fp-list {
  display: flex;
  flex-direction: column;
  max-height: 320px;
  overflow-y: auto;
}
.fp-list > button {
  height: 36px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: none;
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  line-height: 20px;
  color: var(--ink);
  text-align: left;
  white-space: nowrap;
}
.fp-list > button:hover,
.fp-list > button.hv {
  background: var(--hv);
}
.fp-list > button > span {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.fp-list > button > small {
  margin-left: auto;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.fp-list > button > svg {
  flex: none;
  color: var(--link);
}
.fp-hint {
  margin: 0;
  padding: 8px 10px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
</style>
