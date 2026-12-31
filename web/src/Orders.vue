<script setup>
import { ref, onMounted, onBeforeUnmount, computed } from 'vue'
import {
  Search,
  ChevronLeft,
  ChevronRight,
  RefreshCw,
  Play,
  SlidersHorizontal,
  ChevronDown,
  ArrowRight,
} from '@lucide/vue'
import { api, admin, notify } from './api.js'
import { filtersQuery, states, payments, dateText, money, playable, review } from './format.js'
import Blank from './Blank.vue'
import OrderDetail from './OrderDetail.vue'

const props = defineProps({ mode: String })
const emit = defineEmits(['navigate', 'refresh'])
const ledger = props.mode === 'ledger'
const flagged = props.mode === 'review'
const heading = flagged ? '异常订单' : admin ? '全站任务' : ledger ? '消费记录' : '视频任务'
const url = admin ? '/admin/orders' : '/orders'
const limit = 20
const offset = ref(0)
const rows = ref([])
const total = ref(0)
const summary = ref(null)
const loading = ref(true)
const error = ref('')
const keys = ref([])
const filters = ref({})
const more = ref(false)
const current = ref(null)
const applied = ref({})
const hasFilter = computed(() => Object.values(applied.value).some(Boolean))
let request = 0
let timer
let refreshing = false
function label(id) {
  return keys.value.find((k) => k.id === id)?.name || '#' + id
}
async function load(start = offset.value, quiet = false) {
  if (!quiet) loading.value = true
  const generation = ++request
  const query = filtersQuery({ ...applied.value, review: flagged ? 1 : '' }, start, limit)
  try {
    const [data, stats] = await Promise.all([api(url + '?' + query), admin ? api('/admin/summary') : null])
    if (generation !== request) return
    error.value = ''
    if (
      quiet &&
      !admin &&
      data.items?.some((next) =>
        rows.value.some((prev) => prev.id === next.id && prev.payment !== next.payment),
      )
    )
      emit('refresh')
    rows.value = data.items ?? []
    total.value = data.total
    summary.value = stats
    offset.value = start
  } catch (e) {
    if (generation === request) error.value = e.message
  } finally {
    if (generation === request) loading.value = false
  }
}
function search() {
  applied.value = { ...filters.value }
  load(0)
}
function reset() {
  filters.value = {}
  search()
}
function refresh() {
  load()
  emit('refresh')
}
function updated(order) {
  if (!admin && current.value?.payment !== order.payment) emit('refresh')
  current.value = order
  load(offset.value, true)
}
// 只刷新未结任务详情或列表，手工核账期间由详情页控制，避免把旧响应覆盖到新任务。
async function poll() {
  if (document.hidden || loading.value || refreshing) return
  refreshing = true
  try {
    if (current.value) {
      const order = current.value
      if (
        review(order) ||
        (['completed', 'failed'].includes(order.status) &&
          !['pending', 'refunding'].includes(order.payment))
      )
        return
      const result = await api(url + '?id=' + encodeURIComponent(order.id))
      if (current.value === order && result.items?.[0]?.id === order.id) updated(result.items[0])
    } else if (
      rows.value.some(
        (o) => ['queued', 'submitting', 'in_progress'].includes(o.status) || o.payment === 'refunding',
      )
    ) {
      await load(offset.value, true)
    }
  } catch (e) {
    notify(e.message)
  } finally {
    refreshing = false
  }
}
onMounted(() => {
  load()
  if (!admin)
    api('/keys')
      .then((d) => {
        keys.value = d.items ?? []
      })
      .catch((e) => notify(e.message))
  timer = setInterval(poll, 10000)
})
onBeforeUnmount(() => {
  request++
  clearInterval(timer)
})
</script>

<template>
  <section v-if="admin && summary" class="summary panel" aria-label="全站累计数据">
    <div
      v-for="[name, value] in [
        ['累计订单', summary.count],
        ['已结算收入', money(summary.revenue)],
        ['预计采购额', money(summary.cost)],
        ['预计毛利', money(summary.profit)],
      ]"
      :key="name"
    >
      <p>{{ name }}</p>
      <strong>{{ value }}</strong>
    </div>
    <button @click="emit('navigate', 'review')">
      <span>待核实</span><b>{{ summary.reviews }}</b
      ><ArrowRight />
    </button>
  </section>
  <section class="panel">
    <div class="section-title row between">
      <div class="row">
        <h2>{{ heading }}</h2>
        <small v-if="!loading && !error">共 {{ total }} 笔</small>
      </div>
      <button aria-label="刷新订单" :disabled="loading" @click="refresh"><RefreshCw />刷新</button>
    </div>
    <form class="filters" @submit.prevent="search">
      <label class="search"
        ><Search /><input
          v-model.trim="filters[admin ? 'task_id' : 'id']"
          type="search"
          :placeholder="admin ? '输入本站或上游 Task ID' : '输入完整任务号'"
          aria-label="任务号"
      /></label>
      <select v-model="filters.status" aria-label="任务状态">
        <option :value="undefined">全部状态</option>
        <option v-for="(name, key) in states" :key="key" :value="key">{{ name }}</option>
      </select>
      <button type="button" :aria-expanded="more" @click="more = !more">
        <SlidersHorizontal />筛选<ChevronDown />
      </button>
      <button class="primary">查询</button>
      <button v-if="hasFilter || more" type="button" class="link" @click="reset">重置</button>
      <div v-if="more" class="extra">
        <label>模型<input v-model.trim="filters.model" placeholder="完整模型名" /></label>
        <label v-if="admin"
          >用户 ID<input v-model.trim="filters.user_id" inputmode="numeric" pattern="[1-9][0-9]*"
        /></label>
        <label v-if="admin"
          >Key ID<input v-model.trim="filters.key_id" inputmode="numeric" pattern="[1-9][0-9]*"
        /></label>
        <label v-else
          >视频 Key
          <select v-model="filters.key_id">
            <option :value="undefined">全部 Key</option>
            <option v-for="k in keys" :key="k.id" :value="k.id">{{ k.name }} · #{{ k.id }}</option>
          </select>
        </label>
        <label>起始日期<input v-model="filters.from" type="date" :max="filters.to" /></label>
        <label>结束日期<input v-model="filters.to" type="date" :min="filters.from" /></label>
      </div>
    </form>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-else-if="loading" class="blank" role="status">正在加载订单…</p>
    <Blank
      v-else-if="!rows.length"
      :title="
        hasFilter || offset
          ? '没有匹配的订单'
          : flagged
            ? '暂无异常订单'
            : ledger
              ? '暂无消费记录'
              : '暂无视频任务'
      "
      :hint="
        hasFilter || offset
          ? '检查任务号或调整筛选条件。'
          : flagged
            ? '需要核实的扣款和退款会出现在这里。'
            : admin
              ? '用户提交视频任务后，可在这里查看订单。'
              : '通过 API 提交视频任务后，可在这里查看进度和费用。'
      "
    >
      <button v-if="hasFilter || offset" @click="reset">显示全部</button>
      <button v-else-if="!admin" class="primary" @click="emit('navigate', 'keys')">
        管理视频 Key<ArrowRight />
      </button>
      <button v-else-if="!flagged" @click="emit('navigate', 'settings')">查看接入设置</button>
    </Blank>
    <template v-else>
      <div class="scroll">
        <table class="orders">
          <thead>
            <tr>
              <th>模型与任务号</th>
              <th v-if="admin">用户</th>
              <th>创建时间</th>
              <th>视频 Key</th>
              <th v-if="!ledger">生成状态</th>
              <th v-else>预扣</th>
              <th v-if="ledger">已退</th>
              <th>账务状态</th>
              <th>净支出</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="o in rows" :key="o.id" @click="current = o">
              <td class="taskname">
                <button class="link" @click.stop="current = o">{{ o.model }}</button>
                <code :title="o.id">{{ o.id }}</code>
              </td>
              <td v-if="admin" data-label="用户">#{{ o.user_id }}</td>
              <td data-label="创建时间">{{ dateText(o.created_at) }}</td>
              <td class="break" data-label="视频 Key">{{ label(o.key_id) }}</td>
              <td v-if="!ledger" data-label="生成状态">
                <span class="badge" :class="o.status"
                  >{{ states[o.status]
                  }}{{ o.status === 'in_progress' ? ' ' + o.progress + '%' : '' }}</span
                >
              </td>
              <td v-else data-label="预扣">
                {{ ['pending', 'rejected', 'debit_review'].includes(o.payment) ? '—' : money(o.amount) }}
              </td>
              <td v-if="ledger" data-label="已退">
                {{ o.payment === 'refunded' ? money(o.refunded) : '—' }}
              </td>
              <td data-label="账务状态">
                <span class="badge" :class="o.payment">{{ payments[o.payment] }}</span
                ><small v-if="admin && o.risk" class="risk">采购待核对</small>
              </td>
              <td data-label="净支出">
                <b>{{ review(o) ? '待核实' : money(o.net) }}</b>
              </td>
              <td class="detail-button">
                <button class="link" @click.stop="current = o">
                  <Play v-if="playable(o)" />{{ flagged ? '核实' : '详情' }}<ChevronRight />
                </button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="row pagination">
        <button class="icon" aria-label="上一页" :disabled="offset === 0" @click="load(offset - limit)">
          <ChevronLeft />
        </button>
        <span>{{ offset / limit + 1 }} / {{ Math.ceil(total / limit) }}</span>
        <button
          class="icon"
          aria-label="下一页"
          :disabled="offset + limit >= total"
          @click="load(offset + limit)"
        >
          <ChevronRight />
        </button>
      </div>
    </template>
  </section>
  <OrderDetail v-if="current" :order="current" @update="updated" @close="current = null" />
</template>
