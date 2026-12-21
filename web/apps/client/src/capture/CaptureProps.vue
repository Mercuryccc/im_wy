<script setup lang="ts">
/** 截图标注的属性条（原型 Screenshot 的 .cpb）：线宽或笔刷、字号、颜色；马赛克给出提示。 */
import { computed } from 'vue'
import { COLORS, LEVELS, SIZE_NAMES, TOOLS, WIDTH_NAMES, type ColorKey, type Level, type Tool } from './annotate'

const props = defineProps<{ tool: Tool }>()
const width = defineModel<Level>('width', { required: true })
const brush = defineModel<Level>('brush', { required: true })
const size = defineModel<Level>('size', { required: true })
const color = defineModel<ColorKey>('color', { required: true })

const name = computed(() => TOOLS.find((t) => t.tool === props.tool)?.name ?? '')
const mosaic = computed(() => props.tool === 'mosaic')
const level = computed(() => (mosaic.value ? brush.value : width.value))

function setLevel(l: Level): void {
  if (mosaic.value) brush.value = l
  else width.value = l
}
</script>

<template>
  <div
    class="cpb"
    :aria-label="`${name}设置`"
  >
    <b>{{ name }}</b>
    <span
      v-if="tool === 'text'"
      class="pg"
    >
      <span class="pgl">字号</span>
      <div
        class="seg"
        role="group"
        aria-label="字号"
      >
        <button
          v-for="l in LEVELS"
          :key="l"
          type="button"
          :aria-pressed="size === l"
          @click="size = l"
        >
          {{ SIZE_NAMES[l] }}
        </button>
      </div>
    </span>
    <span
      v-else
      class="pg"
    >
      <span class="pgl">{{ mosaic ? '笔刷' : '线宽' }}</span>
      <button
        v-for="l in LEVELS"
        :key="l"
        type="button"
        class="lw"
        :aria-label="WIDTH_NAMES[l]"
        :aria-pressed="level === l"
        @click="setLevel(l)"
      >
        <i :style="{ width: `${4 + 4 * l}px`, height: `${4 + 4 * l}px` }" />
      </button>
    </span>
    <span
      class="vd"
      aria-hidden="true"
    />
    <span
      v-if="mosaic"
      class="pgh"
    >涂抹要遮住的内容，发出后无法还原</span>
    <span
      v-else
      class="pg"
    >
      <span class="pgl">颜色</span>
      <button
        v-for="c in COLORS"
        :key="c.key"
        type="button"
        class="swc"
        :aria-label="c.name"
        :aria-pressed="color === c.key"
        @click="color = c.key"
      >
        <!-- 标注颜色固定用浅色外观的取值，与截出的图一致 -->
        <i
          data-theme="light"
          :class="`k-${c.key}`"
        />
      </button>
    </span>
  </div>
</template>

<style scoped>
/* 尺寸与颜色照原型 Screenshot 的 .cpb */
.cpb {
  height: 44px;
  padding: 0 12px 0 16px;
  gap: 4px;
  border-radius: var(--r-card);
  background: var(--ovl);
  box-shadow: 0 0 0 1px var(--ovl-ln), var(--e3);
  display: flex;
  align-items: center;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink2);
}
.cpb > b {
  margin-right: 12px;
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  color: var(--ink);
}
.cpb .seg > button {
  height: 24px;
  padding: 0 10px;
  font-size: 12px;
}
.pg {
  display: flex;
  align-items: center;
  gap: 4px;
}
.pgl {
  margin-right: 4px;
  color: var(--ink3);
}
.pgh {
  color: var(--ink3);
}
.vd {
  flex: none;
  width: 1px;
  height: 24px;
  margin: 0 8px;
  background: var(--hl);
}
.lw,
.swc {
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: var(--r-ctl-sm);
  background: none;
  display: flex;
  align-items: center;
  justify-content: center;
}
.lw i {
  display: block;
  border-radius: 50%;
  background: var(--ink2);
}
.lw[aria-pressed='true'] {
  background: var(--bl-bg);
}
.lw[aria-pressed='true'] i {
  background: var(--link);
}
.swc {
  position: relative;
}
.swc i {
  display: block;
  width: 18px;
  height: 18px;
  border-radius: 5px;
}
.swc::after {
  content: '';
  position: absolute;
  left: 5px;
  top: 5px;
  width: 18px;
  height: 18px;
  border-radius: 5px;
  box-shadow: inset 0 0 0 1px var(--ink4);
}
.swc[aria-pressed='true'] {
  box-shadow: inset 0 0 0 2px var(--link);
}
.k-r {
  background: var(--bad);
}
.k-o {
  background: var(--warn);
}
.k-b {
  background: var(--bl);
}
.k-g {
  background: var(--ok);
}
.k-k {
  background: var(--ink);
}
</style>
