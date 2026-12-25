<script setup lang="ts">
/**
 * 一组数的柱图（原型的在线人数、近 7 天请求）：strong 里的几根颜色深一些、上面写数；鼠标停上去或用键盘选到时写全。
 * 只有一根能用 Tab 选到，左右方向键换到旁边的。图里另外要画的（例如两天的分界）放默认插槽。
 */
import { computed, ref } from 'vue'
import { ticks, type Column } from './columns'

const props = defineProps<{ list: Column[]; strong: number[]; label: string }>()

const scale = computed(() => ticks(Math.max(0, ...props.list.map((c) => c.n))))
const height = (n: number): number => (n / scale.value[4]!) * 100
const last = computed(() => props.list.length - 1)
const picked = ref<number>()
const box = ref<HTMLElement>()
function move(step: number): void {
  const to = Math.min(last.value, Math.max(0, (picked.value ?? last.value) + step))
  box.value?.querySelectorAll('button')[to]?.focus()
}
</script>

<template>
  <div class="chart">
    <div
      class="axis-y"
      aria-hidden="true"
    >
      <span
        v-for="(t, i) in scale"
        :key="t"
        :style="{ bottom: `${i * 25}%` }"
      >{{ t.toLocaleString('en-US') }}</span>
    </div>
    <div class="plot">
      <i
        v-for="k in 4"
        :key="k"
        class="line"
        :style="{ bottom: `${k * 25}%` }"
      />
      <slot />
      <div
        ref="box"
        class="bars"
        role="group"
        :aria-label="label"
        @keydown.left.prevent="move(-1)"
        @keydown.right.prevent="move(1)"
      >
        <button
          v-for="(c, i) in list"
          :key="c.key"
          type="button"
          :class="{ strong: strong.includes(i), left: i < 2, right: i > last - 2, on: picked === i }"
          :tabindex="i === (picked ?? last) ? 0 : -1"
          :aria-label="c.say"
          @focus="picked = i"
          @blur="picked = undefined"
        >
          <i :style="{ height: `${height(c.n)}%` }" /><em
            v-if="strong.includes(i)"
            :style="{ bottom: `calc(${height(c.n)}% + 4px)` }"
          >{{ c.n.toLocaleString('en-US') }}</em><span class="tip">{{ c.say }}</span>
        </button>
      </div>
    </div>
    <div
      class="axis-x"
      aria-hidden="true"
    >
      <template
        v-for="(c, i) in list"
        :key="c.key"
      >
        <span
          v-if="c.tick"
          :style="{ left: `${((i + 0.5) / list.length) * 100}%` }"
        >{{ c.tick }}</span>
      </template>
    </div>
  </div>
</template>

<style scoped>
.chart { height: 100%; min-height: 304px; padding: 36px 20px 12px 8px; box-sizing: border-box; display: grid; grid-template: minmax(0, 1fr) 28px / 48px minmax(0, 1fr); font-size: 12px; line-height: 18px; color: var(--ink3); font-variant-numeric: tabular-nums; }
.axis-y, .plot, .axis-x { position: relative; }
.axis-y span { position: absolute; right: 12px; transform: translateY(50%); }
.axis-x { grid-column: 2; }
.axis-x span { position: absolute; top: 6px; transform: translateX(-50%); white-space: nowrap; }
.plot { border-bottom: 1px solid var(--fld-ln); }
.line { position: absolute; left: 0; right: 0; height: 1px; background: var(--hl); }
.bars { position: absolute; inset: 0; display: flex; }
.bars button { position: relative; flex: 1 1 0; min-width: 0; height: 100%; padding: 0; border: 0; border-radius: var(--r-ctl-sm) var(--r-ctl-sm) 0 0; background: none; display: flex; align-items: flex-end; justify-content: center; font: inherit; color: var(--ink); }
.bars i { display: block; width: 24px; max-width: calc(100% - 8px); border-radius: 4px 4px 0 0; background: var(--ink3); }
.bars .strong i { background: var(--ink); }
.bars button:hover, .bars .on { background: var(--hv); }
.bars em { position: absolute; left: 50%; transform: translateX(-50%); font-style: normal; font-weight: 500; }
.tip { position: absolute; top: 4px; left: 50%; z-index: 2; display: none; transform: translateX(-50%); padding: 4px 8px; border-radius: var(--r-sm); background: var(--tip); color: var(--on-tip); box-shadow: var(--pop-sh); white-space: nowrap; }
.left .tip { left: 0; transform: none; }
.right .tip { left: auto; right: 0; transform: none; }
.bars button:hover .tip, .bars .on .tip { display: block; }
.bars button:hover em, .bars .on em { visibility: hidden; }
</style>
