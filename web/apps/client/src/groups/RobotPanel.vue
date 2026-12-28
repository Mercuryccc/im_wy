<script setup lang="ts">
/**
 * 群设置「群机器人」页（原型 GroupSettings）：列表、添加、单个机器人的设置、刚得到的地址和密钥，四种内容换着显示。
 * 普通成员只看列表；群主和群管理员才有添加、停用、删除、设置。
 * 原型在添加前就显示 Webhook 地址，接口在添加以后才返回，所以添加、重置后单独显示一次。
 */
import { computed, onBeforeUnmount, ref } from 'vue'
import { formatListTime } from '@im/core'
import type { Robot } from '@im/protocol'
import ImDialog from '../components/ImDialog.vue'
import ImFace from '../components/ImFace.vue'
import ImIcon from '../components/ImIcon.vue'
import { toast } from '../im/notify'
import RobotForm from './RobotForm.vue'
import RobotSecretCard from './RobotSecretCard.vue'
import { changedKeys, draftOf, rebase, ROBOT_FORMATS, useRobots, type RobotDraft } from './robots'

/** manager：抽屉里看到的身份，转让群主后马上就变，不等列表重新取。 */
const props = defineProps<{ convId: number; manager: boolean; me: number }>()
const emit = defineEmits<{ lost: [] }>()
const bots = useRobots(() => props.convId, () => props.me, () => emit('lost'))
const { list, robots, blocked, full, failed, busy, errors, secret, unsaved, keyless, unsureAdd } = bots
void bots.load()

const editId = ref<number>()
const editing = computed(() => robots.value.find((r) => r.id === editId.value))
/** 添加成功后换一张空表单。 */
const formKey = ref(0)
const canManage = computed(() => props.manager && !!list.value?.can_manage)

type Ask = 'url' | 'key' | 'remove'
const asking = ref<{ what: Ask; robot: Robot }>()
const ASKS: Record<Ask, { title: string; body: string; confirm: string; run: (r: Robot) => Promise<boolean> }> = {
  url: { title: '重置 Webhook 地址', body: '重置后旧地址立即失效，正在用它的脚本要换成新地址。', confirm: '重置', run: bots.resetUrl },
  key: { title: '重置签名密钥', body: '重置后旧密钥立即失效，正在用它的脚本要换成新密钥。', confirm: '重置', run: bots.resetKey },
  remove: { title: '删除机器人', body: '删除后地址立即失效，正在用它的脚本不能再推送；已经发出的消息保留。这一操作不能撤销。', confirm: '删除', run: bots.remove },
}

function about(r: Robot): string {
  return [r.desc, ROBOT_FORMATS[r.format]].filter(Boolean).join(' · ')
}

/** 第几次打开、收起设置：返回列表再打开同一个，也是另一张表单。 */
let opened = 0

/** 打开设置时重新取一次：列表是打开抽屉时的，表单里没动过的栏目会跟着换成最新的。 */
function edit(id: number | undefined): void {
  opened += 1
  errors.value = {}
  editId.value = id
  if (id !== undefined) void bots.load()
}

async function add(draft: RobotDraft): Promise<void> {
  if (await bots.add(draft)) formKey.value += 1
}

let gone = false
onBeforeUnmount(() => (gone = true))

/**
 * 保存前再取一次：别人改了同一项就先不提交，表单里会写明改成了什么，核对后再点一次才换成本人填的。
 * 取的时候可能已经返回列表、打开了别的机器人，或关了抽屉：只认点保存时的那一个，照常保存完，要说的用提示说。
 */
async function save(draft: RobotDraft, base: RobotDraft): Promise<void> {
  const from = editing.value
  if (!from || busy.value) return
  if (!changedKeys(base, draft).length) return edit(undefined)
  const at = opened
  const here = () => !gone && opened === at
  const wantSign = draft.sign && !base.sign
  const got = await bots.recheck(wantSign)
  if (!got) return toast(`没有取到最新的设置，“${from.name}”这次没有保存，请稍后重试`, 'bad', 6000)
  const now = robots.value.find((r) => r.id === from.id)
  if (!now) return toast(`“${from.name}”已经被别人删除，没有保存`, 'bad', 6000)
  if (!canManage.value || blocked.value) return toast(`现在不能修改“${from.name}”，没有保存`, 'bad', 6000)
  if (rebase(base, draft, draftOf(now)).length) {
    if (!here()) toast(`“${from.name}”的设置刚被别人改过，这次没有保存，请打开设置核对`, 'warn', 6000)
    return
  }
  const rest = changedKeys(base, draft).length > 0
  if (rest && !(await bots.update(now, base, draft))) {
    const why = Object.values(errors.value).join('；')
    if (here() || !why) return
    // 已经不在这个机器人的表单里：不标到别的表单上
    errors.value = {}
    return toast(`“${from.name}”没有保存：${why}`, 'bad', 6000)
  }
  // 上一次其实已经启用、没收到回应：密钥没有人有，不能让人去问别人
  if (wantSign && now.sign_enabled && keyless.value.includes(from.id)) toast(`已保存。“${from.name}”的签名校验之前已经启用，但没有拿到密钥，请重置一次它的签名密钥`, 'warn', 8000)
  // 本来要启用的，别人刚启用了：表单里写着“保存后显示签名密钥”，要说清楚
  else if (wantSign && now.sign_enabled) toast(`已保存。“${from.name}”的签名校验已经启用，没有新的密钥。可能是别人刚启用的，可以先向对方要；重置一次会让现在的密钥失效`, 'warn', 8000)
  else if (!rest) toast('已保存', 'ok')
  if (here()) edit(undefined)
}

async function confirmAsk(): Promise<void> {
  const ask = asking.value
  if (!ask) return
  await ASKS[ask.what].run(ask.robot)
  asking.value = undefined
}

const card = ref<InstanceType<typeof RobotSecretCard>>()

defineExpose({
  count: computed(() => (list.value ? robots.value.length : undefined)),
  unsaved,
  load: bots.load,
  stay: () => card.value?.stay(),
  /** 按 Esc 时先退回列表；已经在列表时返回 false。 */
  back(): boolean {
    if (secret.value) card.value?.done()
    else if (editing.value) edit(undefined)
    else return false
    return true
  },
})
</script>

<template>
  <div class="rbp">
    <RobotSecretCard
      v-if="secret"
      ref="card"
      :secret="secret"
      :unsaved="unsaved"
      @copied="secret.copied.push($event)"
      @done="secret = undefined"
    />

    <!-- 显示密钥时只藏起来：填了还没保存的要留着 -->
    <div
      v-show="!secret"
      class="rbp"
    >
      <div
        v-if="list && failed"
        class="note s-warn"
        role="alert"
      >
        <ImIcon
          name="warn"
          :size="16"
        />
        <span class="fill">{{ unsureAdd ? '刚才的添加没有收到结果，列表也没有取到。请先重试，看看列表里有没有' : '群机器人没有取到最新的，下面可能不是最新情况' }}</span>
        <button
          type="button"
          class="btn btn-sm"
          @click="bots.load()"
        >
          重试
        </button>
      </div>

      <!-- 单个机器人的设置 -->
      <template v-if="editing && canManage">
        <button
          type="button"
          class="btn btn-sm btn-g bk"
          @click="edit(undefined)"
        >
          <ImIcon
            name="arrow-left"
            :size="16"
          />
          返回列表
        </button>
        <div
          v-if="blocked"
          class="note s-warn"
        >
          <ImIcon
            name="warn"
            :size="16"
          />
          <span>{{ blocked }}，现在不能修改“{{ editing.name }}”的设置。</span>
        </div>
        <section
          v-else
          class="card sec addb"
        >
          <div class="sech">
            <span class="lb">机器人设置</span>
          </div>
          <RobotForm
            :key="editing.id"
            :robot="editing"
            :busy="busy"
            :errors="errors"
            @submit="save"
          >
            <button
              type="submit"
              class="btn btn-p sv"
              :disabled="busy"
            >
              保存
            </button>
          </RobotForm>
        </section>
        <section class="card sts">
          <div class="str">
            <span class="stt">
              <span>Webhook 地址</span>
              <small>只在添加和重置时显示一次；重置后旧地址立即失效</small>
            </span>
            <button
              type="button"
              class="btn btn-sm"
              @click="asking = { what: 'url', robot: editing }"
            >
              重置地址
            </button>
          </div>
          <div
            v-if="editing.sign_enabled"
            class="str"
          >
            <span class="stt">
              <span>签名密钥</span>
              <small>{{ keyless.includes(editing.id) ? '签名校验已经启用，但没有拿到密钥，请重置一次' : '只在启用签名和重置时显示一次；重置后旧密钥立即失效' }}</small>
            </span>
            <button
              type="button"
              class="btn btn-sm"
              @click="asking = { what: 'key', robot: editing }"
            >
              重置密钥
            </button>
          </div>
        </section>
      </template>

      <!-- 还没取到 -->
      <div
        v-else-if="!list"
        class="note"
      >
        <ImIcon
          name="info"
          :size="16"
        />
        <span class="fill">{{ failed ? '群机器人没有取到' : '正在读取…' }}</span>
        <button
          v-if="failed"
          type="button"
          class="btn btn-sm"
          @click="bots.load()"
        >
          重试
        </button>
      </div>

      <template v-else>
        <div
          v-if="blocked"
          class="note s-warn"
        >
          <ImIcon
            name="warn"
            :size="16"
          />
          <span>{{ blocked }}，不能添加{{ robots.length ? '，已有的机器人也暂停推送，配置都保留' : '' }}。</span>
        </div>
        <div
          v-if="robots.length"
          class="rbl"
        >
          <div
            v-for="r in robots"
            :key="r.id"
            class="card rb"
          >
            <ImFace
              :name="r.name"
              shape="square"
              :size="40"
              aria-hidden="true"
            />
            <span class="rbt">
              <span class="mnt">
                <b
                  class="ell"
                  :title="r.name"
                >{{ r.name }}</b>
                <span
                  class="st"
                  :class="r.status === 'active' ? 's-ok' : 's-neu'"
                ><i />{{ r.status === 'active' ? '已启用' : r.disabled_by_admin ? '系统管理员已停用' : '已停用' }}</span>
              </span>
              <small
                class="ell"
                :title="about(r)"
              >{{ about(r) }}</small>
              <small class="num">{{ r.last_pushed_at ? `最近推送 ${formatListTime(Date.parse(r.last_pushed_at))}` : '还没有推送过' }}</small>
            </span>
            <span
              v-if="canManage"
              class="ma"
            >
              <button
                type="button"
                class="btn btn-sm"
                :aria-label="`设置 ${r.name}`"
                @click="edit(r.id)"
              >
                设置
              </button>
              <button
                v-if="r.status === 'active' || !r.disabled_by_admin"
                type="button"
                class="btn btn-sm"
                :aria-label="`${r.status === 'active' ? '停用' : '启用'} ${r.name}`"
                :disabled="busy"
                @click="bots.setEnabled(r, r.status !== 'active')"
              >
                {{ r.status === 'active' ? '停用' : '启用' }}
              </button>
              <button
                type="button"
                class="btn btn-sm btn-d"
                :aria-label="`删除 ${r.name}`"
                @click="asking = { what: 'remove', robot: r }"
              >
                删除
              </button>
            </span>
          </div>
        </div>
        <p
          v-else-if="!canManage || blocked"
          class="help"
        >
          还没有机器人
        </p>

        <section
          v-if="canManage && !blocked && !full"
          class="card sec addb"
        >
          <div class="sech">
            <span class="lb">添加机器人</span>
          </div>
          <RobotForm
            :key="formKey"
            :busy="busy"
            :errors="errors"
            @submit="add"
          >
            <div class="adf">
              <span class="help"><ImIcon
                name="lock"
                :size="14"
              />添加后显示 Webhook 地址，只显示一次。地址只在内网可用；系统管理员可在后台全局关闭群机器人。</span>
              <span
                v-if="unsureAdd"
                class="help"
                role="status"
              >{{ failed ? '取到最新的列表以后才能再添加' : '正在核对列表…' }}</span>
              <button
                v-else
                type="submit"
                class="btn btn-p"
                :disabled="busy"
              >
                {{ busy ? '正在处理…' : '添加' }}
              </button>
            </div>
          </RobotForm>
        </section>
        <div
          v-else-if="!blocked"
          class="note"
        >
          <ImIcon
            name="info"
            :size="16"
          />
          <span>{{ canManage ? `本群机器人已达上限（${list.max_robots} 个），删除不用的才能再添加。` : '群主和群管理员可以添加或移除机器人；机器人只能往群里发消息，读不到群聊内容。' }}</span>
        </div>
      </template>
    </div>

    <ImDialog
      v-if="asking"
      :title="ASKS[asking.what].title"
      :body="`“${asking.robot.name}”：${ASKS[asking.what].body}`"
      :confirm-text="ASKS[asking.what].confirm"
      danger
      :busy="busy"
      @confirm="confirmAsk"
      @cancel="asking = undefined"
    />
  </div>
</template>

<style scoped>
.rbp {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.rbp .note {
  align-items: center;
}
.rbp .note > :first-child {
  margin-top: 0;
}
.rbp .help {
  margin: 0;
}
.rbl {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.rb {
  padding: 12px 12px 12px 16px;
  display: flex;
  align-items: center;
  gap: 12px;
}
.rbt,
.stt {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.rbt small,
.stt small {
  font-size: 12px;
  line-height: 18px;
  color: var(--ink3);
}
.mnt {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 14px;
  line-height: 22px;
}
.mnt b {
  font-weight: 500;
}
.ma {
  flex: none;
  display: flex;
  gap: 8px;
}
.addb {
  gap: 16px;
}
.adf {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 12px;
}
.adf .help {
  align-self: stretch;
  display: flex;
  align-items: flex-start;
  gap: 6px;
}
.adf .help svg {
  flex: none;
  margin-top: 2px;
}
.sv {
  align-self: flex-end;
}
.bk {
  align-self: flex-start;
  margin: -8px 0 -4px -8px;
}
.sts {
  padding: 4px 16px;
}
.str {
  min-height: 64px;
  padding: 12px 0;
  display: flex;
  align-items: center;
  gap: 16px;
  border-bottom: 1px solid var(--hl);
  font-size: 14px;
  line-height: 22px;
}
.str:last-child {
  border-bottom: 0;
}
</style>
