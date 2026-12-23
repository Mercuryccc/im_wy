<script setup lang="ts">
/** 发布公告右侧的设置（原型 NoticeCompose）：发布范围、提醒方式、发布前核对。 */
import { computed, ref } from 'vue'
import { noticeScopeText } from '@im/core'
import type { DeptRef } from '@im/protocol'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import ImSwitch from '../components/ImSwitch.vue'
import { avatarOf, book, bookTick } from '../im/session'
import { recipientCount, scopeOf, type ComposeForm } from './compose'
import ScopeDialog from './ScopeDialog.vue'
import { composeOptions } from './state'

const props = defineProps<{ value: ComposeForm }>()
/** 就是正在写的那一份（compose.ts 的 form），在这里直接改。 */
const form = computed(() => props.value)

const picking = ref(false)
const all = computed(() => !!composeOptions.value?.can_publish_all)
const kinds = computed(() => [
  ...(all.value ? [{ key: 'all' as const, label: '全员', hint: `全单位 ${composeOptions.value?.all_user_count ?? 0} 人` }] : []),
  { key: 'depts' as const, label: '按部门', hint: '选择一个或多个部门' },
  { key: 'users' as const, label: '指定人员', hint: '按人选择，可跨部门' },
])

/** 可以署名的部门：系统管理员任选，部门管理员只能选自己管理的。 */
const publishDepts = computed<DeptRef[]>(() => {
  void bookTick.value
  if (!all.value) return composeOptions.value?.publish_depts ?? []
  const out: DeptRef[] = []
  const walk = (parent: number | null) => {
    for (const d of book.childrenOf(parent)) {
      out.push({ id: d.id, name: book.deptPath(d.id).map((x) => x.name).join(' / ') })
      walk(d.id)
    }
  }
  walk(null)
  return out
})
const publisher = computed(() => {
  void bookTick.value
  return book.me?.display_name ?? ''
})
const countText = computed(() => {
  if (!scopeOf(form.value)) return '还没有选择'
  return recipientCount.value === undefined ? '正在计算…' : noticeScopeText(form.value.kind, recipientCount.value)
})
const uploading = computed(() => form.value.files.some((x) => !x.fileId))
</script>

<template>
  <div class="side">
    <p class="note">
      <ImIcon
        name="info"
        :size="16"
      /><span>{{ all ? '你是系统管理员，可向全员发布。' : '你是部门管理员，只能向自己管理的部门和其中的人员发布。' }}公告会同时出现在接收人的公告列表和会话通知里。</span>
    </p>
    <section
      class="card sec"
      aria-labelledby="h-scope"
    >
      <div class="sech">
        <span
          id="h-scope"
          class="lb"
        >发布范围</span><span class="num c-ink2 scn">{{ countText }}</span>
      </div>
      <div
        class="opts"
        role="radiogroup"
        aria-labelledby="h-scope"
      >
        <button
          v-for="k in kinds"
          :key="k.key"
          type="button"
          class="opt"
          role="radio"
          :aria-checked="form.kind === k.key"
          @click="form.kind = k.key"
        >
          <i class="rdo" /><span class="opl"><b>{{ k.label }}</b><small>{{ k.hint }}</small></span>
        </button>
      </div>
      <div
        v-if="form.kind !== 'all'"
        class="chs"
      >
        <template v-if="form.kind === 'depts'">
          <span
            v-for="d in form.depts"
            :key="d.id"
            class="chip"
          >{{ d.name }}<button
            type="button"
            class="cx"
            :aria-label="`移除${d.name}`"
            @click="form.depts = form.depts.filter((x) => x.id !== d.id)"
          ><ImIcon
            name="close"
            :size="14"
          /></button></span>
        </template>
        <template v-else>
          <span
            v-for="u in form.users"
            :key="u.id"
            class="chip"
          ><ImFace
            :name="u.display_name"
            :size="20"
            :user="{ id: u.id, avatar_ver: avatarOf(u.id) }"
            aria-hidden="true"
          />{{ u.display_name }}<button
            type="button"
            class="cx"
            :aria-label="`移除${u.display_name}`"
            @click="form.users = form.users.filter((x) => x.id !== u.id)"
          ><ImIcon
            name="close"
            :size="14"
          /></button></span>
        </template>
        <button
          type="button"
          class="btn btn-t"
          @click="picking = true"
        >
          <ImIcon
            name="plus"
            :size="16"
          />{{ form.kind === 'depts' ? '添加部门' : '添加人员' }}
        </button>
      </div>
      <p class="sch">
        <ImIcon
          name="info"
          :size="14"
        /><span>{{ form.kind === 'all' ? '全单位的人都会收到。只有系统管理员可以选全员。' : form.kind === 'depts' ? '包含下级部门；已停用的账号不算' : '已停用的账号不算' }}</span>
      </p>
    </section>
    <section
      class="card sec"
      aria-labelledby="h-imp"
    >
      <div class="sech">
        <span
          id="h-imp"
          class="lb"
        >提醒方式</span>
      </div>
      <div class="swr">
        <span class="swl"><b>重要公告</b><small>接收人打开客户端时弹窗显示，点“我已阅读”后才能关闭；未读名单可一键提醒。</small></span>
        <ImSwitch
          v-model="form.important"
          aria-label="重要公告"
        />
      </div>
    </section>
    <section
      class="card sec"
      aria-labelledby="h-sum"
    >
      <div class="sech">
        <span
          id="h-sum"
          class="lb"
        >发布前核对</span>
      </div>
      <dl class="kvs">
        <dt>发布部门</dt>
        <dd>
          <span class="sel"><select
            v-model="form.publishDeptId"
            class="ipt ipt-sm"
            aria-label="发布部门"
          >
            <option
              v-if="!form.publishDeptId"
              :value="0"
            >请选择</option>
            <option
              v-for="d in publishDepts"
              :key="d.id"
              :value="d.id"
            >{{ d.name }}</option>
          </select><ImIcon
            name="chevron-down"
            :size="16"
          /></span>
        </dd>
        <dt>发布人</dt><dd>{{ publisher }}</dd>
        <dt>接收人</dt><dd class="num">
          {{ countText }}
        </dd>
        <dt>类型</dt><dd>{{ form.important ? '重要公告（弹窗提醒）' : '普通公告' }}</dd>
        <dt>附件</dt><dd class="num">
          {{ form.files.length ? `${form.files.length} 个${uploading ? '，正在上传' : ''}` : '没有' }}
        </dd>
      </dl>
    </section>
  </div>
  <ScopeDialog
    v-if="picking && form.kind !== 'all'"
    :kind="form.kind"
    :depts="form.depts"
    :users="form.users"
    @depts="form.depts = $event"
    @users="form.users = $event"
    @close="picking = false"
  />
</template>

<style scoped>
.side {
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.side > * {
  flex: none;
  margin: 0;
}
.side .note,
.scn {
  font-size: 12px;
  line-height: 18px;
}
.opts {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.opt {
  width: 100%;
  height: 52px;
  padding: 0 12px;
  border: 1px solid var(--card-ln);
  border-radius: var(--r-ctl);
  background: none;
  display: flex;
  align-items: center;
  gap: 12px;
  text-align: left;
  color: var(--ink);
}
.opt:hover {
  background: var(--hv);
}
.opt[aria-checked='true'] {
  border-color: var(--bl-ln);
  background: var(--bl-bg);
}
.rdo {
  flex: none;
  width: 16px;
  height: 16px;
  border: 1.5px solid var(--ctl-ln);
  border-radius: 50%;
  background: var(--fld);
}
.opt[aria-checked='true'] small {
  color: var(--ink2);
}
.opt[aria-checked='true'] .rdo {
  border: 5px solid var(--bl);
  background: var(--on-bl);
}
.opl {
  display: flex;
  flex-direction: column;
}
.opl b,
.swl b {
  font-size: 14px;
  line-height: 20px;
  font-weight: 500;
}
.opl small,
.swl small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.chs {
  max-height: 160px;
  overflow-y: auto;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.chip {
  padding-right: 2px;
  gap: 6px;
}
.cx {
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: var(--r-sm);
  background: none;
  color: var(--ink3);
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
.cx:hover {
  background: var(--hv);
}
.sch {
  margin: 0;
  display: flex;
  align-items: flex-start;
  gap: 6px;
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.sch svg {
  flex: none;
  margin-top: 2px;
}
.swr {
  display: flex;
  align-items: flex-start;
  gap: 16px;
}
.swl {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.kvs {
  margin: 0;
  display: grid;
  grid-template-columns: 64px minmax(0, 1fr);
  align-items: center;
  gap: 6px 12px;
  font-size: 13px;
  line-height: 20px;
}
.kvs dt {
  color: var(--ink3);
}
.kvs dd {
  margin: 0;
}
.kvs .sel {
  width: 100%;
}
</style>
