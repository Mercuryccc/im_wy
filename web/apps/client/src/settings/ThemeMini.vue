<script setup lang="ts">
/**
 * 外观设置里的迷你预览（原型 Settings 的 .mini）：一个缩小的工作区，
 * 元素上带 data-theme，所以用的是那一套主题的令牌。
 */
defineProps<{ theme: 'light' | 'dark' }>()
</script>

<template>
  <span
    class="mini"
    :data-theme="theme"
    aria-hidden="true"
  >
    <span class="mtb"><i class="mmk" /><i class="msr" /></span>
    <span class="mbd">
      <span class="mrl"><i class="on" /><i /><i /><i /></span>
      <span class="mls">
        <i class="mr on"><i class="ma c1" /><i class="ml" /></i>
        <i class="mr"><i class="ma c3" /><i class="ml" /></i>
        <i class="mr"><i class="ma c4" /><i class="ml" /></i>
        <i class="mr"><i class="ma c6" /><i class="ml" /></i>
      </span>
      <span class="msh"><i class="mb1" /><i class="mb2" /><i class="mb3" /><i class="mcp" /></span>
    </span>
  </span>
</template>

<style scoped>
.mini {
  position: relative;
  height: 136px;
  border-radius: 10px;
  overflow: hidden;
  background: var(--frame);
  box-shadow: inset 0 0 0 1px var(--hl);
  display: flex;
  flex-direction: column;
}
.mini i {
  display: block;
  font-style: normal;
}
.mtb {
  flex: 0 0 18px;
  padding: 0 8px;
  display: flex;
  align-items: center;
  gap: 6px;
}
.mmk {
  width: 8px;
  height: 8px;
  border-radius: 2px;
  background: var(--bl);
}
.msr {
  width: 72px;
  height: 6px;
  margin: 0 auto;
  border-radius: 3px;
  background: var(--gs);
}
.mbd {
  flex: 1;
  min-height: 0;
  display: flex;
}
.mrl {
  flex: 0 0 20px;
  padding-top: 4px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 5px;
}
.mrl i {
  width: 8px;
  height: 8px;
  border-radius: 3px;
  background: var(--hl);
}
.mrl i.on {
  width: 12px;
  height: 8px;
  border-radius: 3px;
  background: var(--bl);
}
.mls {
  flex: 0 0 64px;
  padding: 2px 4px 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.mr {
  height: 16px;
  padding: 0 4px;
  border-radius: 5px;
  display: flex;
  align-items: center;
  gap: 4px;
}
.mr.on {
  background: var(--sel);
  box-shadow: 0 0 0 1px var(--sel-ln), var(--sel-sh);
}
.ma {
  flex: none;
  width: 9px;
  height: 9px;
  border-radius: 50%;
  box-shadow: inset 0 0 0 1px var(--av-ring);
}
.ml {
  flex: 1;
  height: 4px;
  border-radius: 2px;
  background: var(--hl);
}
.mr.on .ml {
  background: var(--ink4);
}
.msh {
  flex: 1;
  min-width: 0;
  margin: 0 6px 6px 0;
  padding: 10px;
  border-radius: 7px;
  background: var(--sheet);
  box-shadow: 0 0 0 1px var(--sheet-ln);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.mb1,
.mb2,
.mb3 {
  height: 12px;
  border-radius: 6px 6px 6px 2px;
}
.mb1 {
  width: 62%;
  background: var(--bub);
  box-shadow: inset 0 0 0 1px var(--bub-ln);
}
.mb2 {
  width: 44%;
  background: var(--bub);
  box-shadow: inset 0 0 0 1px var(--bub-ln);
}
.mb3 {
  width: 50%;
  align-self: flex-end;
  border-radius: 6px 6px 2px 6px;
  background: var(--me);
}
.mcp {
  height: 16px;
  margin-top: auto;
  border-radius: 5px;
  background: var(--cbox);
  box-shadow: 0 0 0 1px var(--cbox-ln);
}
</style>
