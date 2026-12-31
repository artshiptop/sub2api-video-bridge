<script setup>
import { computed, ref } from 'vue'
import { Download, Copy, BadgeCheck, Clock } from '@lucide/vue'
import { admin, prefix, api, copy, notify, expired } from './api.js'
import { money, states, payments, entryStates, dateText, review, playable } from './format.js'
import Modal from './Modal.vue'

const props = defineProps({ order: { type: Object, required: true } })
const emit = defineEmits(['update', 'close'])
const mediaPath = admin ? '/api/admin/orders/' : '/v1/videos/'
const stream = computed(() => prefix + mediaPath + encodeURIComponent(props.order.id) + '/content')
const videoError = ref('')
const checkingVideo = ref(false)
const gone = '成片已过期，无法继续播放或下载。'
async function diagnoseVideo() {
  if (checkingVideo.value) return
  checkingVideo.value = true
  videoError.value = '正在检查成片状态…'
  // video 的 error 事件没有 HTTP 状态码，同源 HEAD 可以避免再次下载完整视频。
  try {
    const response = await fetch(stream.value, {
      method: 'HEAD',
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      signal: AbortSignal.timeout(10000),
    })
    if (response.status === 401) expired.value = true
    else if (response.status === 403) videoError.value = '无权访问成片，请从原站菜单重新进入。'
    else if (response.status === 410) videoError.value = gone
    else if (response.status === 502) videoError.value = '视频渠道暂时不可用，请稍后重试。'
    else videoError.value = '当前无法播放成片，请稍后重试或更换浏览器。'
  } catch {
    videoError.value = '无法检查成片状态，请检查网络后重试。'
  } finally {
    checkingVideo.value = false
  }
}
const action = ref('')
const reason = ref('')
const busy = ref(false)
const error = ref('')
const uncertain = ref(false)
const debit = computed(() => props.order.payment === 'debit_review')
async function reconcile(choice) {
  const refresh = choice === 'refresh'
  if (busy.value || (!refresh && uncertain.value)) return
  if (!refresh && choice !== 'check' && (!choice || !reason.value.trim())) return
  busy.value = true
  error.value = ''
  try {
    // 核实结论只适用于管理员看到的那一次扣款或退款，冲突后必须重新核对。
    if (!refresh) {
      await api('/admin/orders/' + encodeURIComponent(props.order.id) + '/reconcile', {
        action: choice,
        reason: reason.value.trim(),
        review_version: props.order.review_version,
        payment: props.order.payment,
      })
    }
    const data = await api('/admin/orders?id=' + encodeURIComponent(props.order.id))
    if (data.items?.[0]?.id !== props.order.id) throw new Error('未能重新读取订单，请刷新后核对。')
    emit('update', data.items[0])
    notify(review(data.items[0]) ? '仍待核实，请核对原站流水。' : '订单状态已更新')
    action.value = ''
    reason.value = ''
    uncertain.value = false
  } catch (e) {
    error.value = e.message
    if (e.status === 409 || choice !== 'check') uncertain.value = true
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal wide title="任务详情" :lock="busy" @close="emit('close')">
    <div class="stack">
      <div>
        <div class="row between">
          <h3>{{ order.model }}</h3>
          <span class="badge" :class="order.status">{{ states[order.status] }}</span>
        </div>
        <div class="row task-id">
          <span v-if="admin">本站 Task ID</span>
          <code>{{ order.id }}</code
          ><button class="icon" aria-label="复制任务号" @click="copy(order.id)"><Copy /></button>
        </div>
        <div v-if="admin" class="row task-id">
          <span>上游 Task ID</span>
          <template v-if="order.upstream_id">
            <code>{{ order.upstream_id }}</code
            ><button class="icon" aria-label="复制上游 Task ID" @click="copy(order.upstream_id)"><Copy /></button>
          </template>
          <small v-else>尚未获得（可能尚未受理或上游拒绝）</small>
        </div>
      </div>
      <template v-if="playable(order)">
        <video
          v-if="!videoError"
          :src="stream"
          controls
          playsinline
          preload="metadata"
          @error="diagnoseVideo"
        ></video>
        <p v-else class="warn" role="alert">{{ videoError }}</p>
        <div class="row between wrap">
          <small v-if="!videoError">成片有保留期限，请及时下载。</small>
          <button v-else-if="!checkingVideo && videoError !== gone" @click="videoError = ''">
            重新加载成片
          </button>
          <a v-if="!videoError" class="primary" :href="stream" :download="order.id + '.mp4'"
            ><Download />下载成片</a
          >
        </div>
      </template>
      <div v-if="order.status === 'in_progress' || order.status === 'queued'" class="row">
        <progress max="100" :value="order.progress"></progress>{{ order.progress }}%
      </div>
      <p v-if="admin && order.risk" class="warn">
        渠道可能已接单，预计采购额已计入统计。请核对实际渠道账单。
      </p>
      <div v-if="order.message || order.error_code || order.error_type" class="warn task-error">
        <p v-if="order.message">{{ order.message }}</p>
        <div v-if="order.error_code || order.error_type" class="row wrap">
          <span v-if="order.error_code">错误码 <code>{{ order.error_code }}</code></span>
          <span v-if="order.error_type">类型 <code>{{ order.error_type }}</code></span>
          <button
            class="icon"
            aria-label="复制错误信息"
            @click="copy([order.error_code, order.error_type, order.message].filter(Boolean).join('\n'))"
          ><Copy /></button>
        </div>
      </div>
      <dl>
        <div>
          <dt>规格</dt>
          <dd>{{ order.resolution }} · {{ order.seconds }} 秒</dd>
        </div>
        <div>
          <dt>计价类型</dt>
          <dd>{{ order.reference ? '含参考视频' : '普通生成' }}</dd>
        </div>
        <div>
          <dt>视频 Key</dt>
          <dd>#{{ order.key_id }}</dd>
        </div>
        <div v-if="admin">
          <dt>用户</dt>
          <dd>#{{ order.user_id }}</dd>
        </div>
        <div>
          <dt>创建时间</dt>
          <dd>{{ dateText(order.created_at) }}</dd>
        </div>
        <div>
          <dt>最近更新</dt>
          <dd>{{ dateText(order.updated_at) }}</dd>
        </div>
        <div v-if="admin">
          <dt>预计采购额</dt>
          <dd>{{ money(order.cost) }}</dd>
        </div>
      </dl>
      <div class="row between">
        <h3>资金流水</h3>
        <span class="badge" :class="order.payment">{{ payments[order.payment] }}</span>
      </div>
      <div class="ledger">
        <div v-for="e in order.events" :key="e.ref" class="entry">
          <BadgeCheck v-if="e.status === 'confirmed'" /><Clock v-else />
          <div>
            <b>{{ e.operation === 'add' ? '退款' : '预扣' }} · {{ entryStates[e.status] }}</b>
            <small>{{ dateText(e.created_at) }}</small>
            <code>{{ e.ref }}</code>
          </div>
          <b>{{ money(e.amount) }}</b>
        </div>
        <p v-if="!order.events?.length">暂无资金记录</p>
        <div class="row between wrap">
          <span v-if="order.payment === 'refunded'">已退 {{ money(order.refunded) }}</span>
          <b>净支出 {{ review(order) ? '待核实' : money(order.net) }}</b>
        </div>
      </div>
      <form v-if="admin && review(order)" class="stack" @submit.prevent="reconcile(action)">
        <div class="row between">
          <h3>核实{{ debit ? '扣款' : '退款' }}</h3>
          <button v-if="uncertain" type="button" :disabled="busy" @click="reconcile('refresh')">
            刷新详情
          </button>
          <button v-else type="button" :disabled="busy" @click="reconcile('check')">核查原站流水</button>
        </div>
        <p class="warn">请对照操作号、用户、方向和金额。仅凭余额或未查到流水，无法确认资金是否变动。</p>
        <label
          >人工核实结果
          <select v-model="action" required :disabled="busy || uncertain">
            <option value="" disabled>请选择结果</option>
            <option value="confirm">原{{ debit ? '扣款' : '退款' }}已入账</option>
            <option value="not_applied">原{{ debit ? '扣款' : '退款' }}未执行</option>
          </select>
        </label>
        <template v-if="action">
          <p v-if="action === 'confirm'" class="warn">
            {{
              debit
                ? '确认已扣后，将登记退款。请先确认原扣款确实发生。'
                : '确认后订单将标为已退款，不再重新入账。'
            }}
          </p>
          <p v-if="action === 'not_applied'" class="warn">
            {{ debit ? '确认后将终止订单。' : '确认后将重试退款。若已入账，可能重复退款。' }}
          </p>
          <label
            >凭证说明<textarea
              v-model="reason"
              required
              maxlength="120"
              rows="2"
              placeholder="填写核对凭证和处理依据，请勿填写密钥"
              :disabled="busy || uncertain"
            ></textarea>
          </label>
          <button class="destructive" :disabled="busy || uncertain || !reason.trim()">
            确认提交核实结果
          </button>
        </template>
        <p v-if="error" class="error" role="alert">{{ error }}</p>
      </form>
    </div>
  </Modal>
</template>
