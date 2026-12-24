<script setup lang="ts">
/** 记录的筛选（原型 AdminApps“调用记录”右上角）：选了就查，每查一次服务端会记一条操作日志。 */
import type { OpenApp } from '@im/protocol'
import type { RecordFilter } from './records'
import { PERIODS } from './results'

defineProps<{ apps: Array<Pick<OpenApp, 'id' | 'name'>>; loading?: boolean }>()
const emit = defineEmits<{ search: [] }>()
const filter = defineModel<RecordFilter>({ required: true })
const RESULTS = [{ key: '', label: '全部结果' }, { key: 'success', label: '成功' }, { key: 'failed', label: '未成功' }]
</script>

<template>
  <div class="filters">
    <el-select
      v-model="filter.app"
      aria-label="应用"
      style="width: 176px"
      filterable
      @change="emit('search')"
    >
      <el-option
        label="全部应用"
        :value="0"
      />
      <el-option
        v-for="a in apps"
        :key="a.id"
        :label="a.name"
        :value="a.id"
      />
    </el-select>
    <el-select
      v-model="filter.result"
      aria-label="结果"
      style="width: 128px"
      :empty-values="[null, undefined]"
      @change="emit('search')"
    >
      <el-option
        v-for="r in RESULTS"
        :key="r.key"
        :label="r.label"
        :value="r.key"
      />
    </el-select>
    <el-select
      v-model="filter.period"
      aria-label="日期"
      style="width: 136px"
      @change="emit('search')"
    >
      <el-option
        v-for="p in PERIODS"
        :key="p.key"
        :label="p.label"
        :value="p.key"
      />
    </el-select>
    <el-button
      :loading="loading"
      @click="emit('search')"
    >
      刷新
    </el-button>
  </div>
</template>

<style scoped>
.filters { display: flex; flex-wrap: wrap; gap: 8px; }
</style>
