<script setup lang="ts">
/** 初始密码只在接口响应里出现一次：在这里显示，提示管理员立即保存；关掉就看不到了。 */
import { ref } from 'vue'
import { AdminTable, NoteBar, failResult, okResult } from '../../components/common'

export interface PasswordRow {
  id: number
  name: string
  username: string
  password: string
  /** 批量重置时这个人没有成功的原因。 */
  error?: string
}

const visible = ref(false)
const title = ref('')
const rows = ref<PasswordRow[]>([])

/** 上一次的还没关掉：接在一起显示，没保存的不能盖掉；同一个人只留最新的密码。 */
function show(heading: string, list: PasswordRow[]): void {
  const old = visible.value ? rows.value.filter((r) => !list.some((n) => n.id === r.id)) : []
  rows.value = [...list, ...old]
  title.value = old.length ? `初始密码（共 ${rows.value.filter((r) => r.password).length} 人）` : heading
  visible.value = true
}

async function copy(): Promise<void> {
  const text = rows.value.filter((r) => r.password).map((r) => (rows.value.length > 1 ? `${r.name}\t${r.username}\t${r.password}` : r.password)).join('\n')
  try {
    await navigator.clipboard.writeText(text)
    okResult('已复制')
  } catch {
    failResult('剪贴板用不了，请选中密码手动复制')
  }
}

/** 关掉后不留在内存里。 */
function closed(): void {
  rows.value = []
}

defineExpose({ show, visible })
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="title"
    width="480px"
    align-center
    :close-on-click-modal="false"
    :close-on-press-escape="false"
    @closed="closed"
  >
    <NoteBar kind="warn">
      初始密码只显示这一次，关闭后无法再看到。请立即保存，当面或经内部渠道交给本人。
    </NoteBar>
    <div class="list">
      <AdminTable
        :columns="[{ prop: 'name', label: '姓名', width: 112 }, { prop: 'username', label: '登录账号', width: 128 }, { prop: 'password', label: '初始密码', slot: true }]"
        :rows="rows"
      >
        <template #cell-password="{ row }">
          <span
            v-if="row.error"
            class="failed"
          >{{ row.error }}</span>
          <code v-else>{{ row.password }}</code>
        </template>
      </AdminTable>
    </div>
    <template #footer>
      <el-button @click="copy">
        复制{{ rows.length > 1 ? '全部' : '密码' }}
      </el-button>
      <el-button
        type="primary"
        @click="visible = false"
      >
        已保存，关闭
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.list { max-height: 360px; margin-top: 16px; overflow: auto; border: 1px solid var(--card-ln); border-radius: var(--r-card); }
code { font-family: Consolas, 'Courier New', monospace; font-size: 14px; letter-spacing: .04em; color: var(--ink); user-select: all; }
.failed { color: var(--bad-tx); }
</style>
