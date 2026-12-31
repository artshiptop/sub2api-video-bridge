<script setup>
import { ref, computed, onMounted } from 'vue'
import { Search, RefreshCw } from '@lucide/vue'
import { api, admin, notify } from './api.js'
import { money, unit } from './format.js'
import Modal from './Modal.vue'
import Blank from './Blank.vue'

defineEmits(['settings'])
const prices = ref([])
const revision = ref(null)
const stale = ref(false)
const model = ref('')
const res = ref('')
const reference = ref('')
const loading = ref(true)
const saving = ref(false)
const error = ref('')
const saveError = ref('')
const tier = ref(null)
const filtered = computed(() =>
  prices.value.filter(
    (p) =>
      p.model.toLowerCase().includes(model.value.trim().toLowerCase()) &&
      (!res.value || res.value === p.resolution) &&
      (!reference.value || reference.value === String(p.reference)),
  ),
)
async function load() {
  tier.value = null
  error.value = ''
  loading.value = true
  try {
    const result = await api(admin ? '/admin/prices' : '/prices')
    prices.value = result.items ?? []
    revision.value = result.revision
    stale.value = false
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}
function edit(price) {
  tier.value = { ...price }
  saveError.value = ''
}
async function save() {
  if (saving.value || stale.value) return
  saving.value = true
  saveError.value = ''
  const { model, resolution, reference, enabled, model_multiplier, fixed_price } = tier.value
  try {
    await api('/admin/prices', {
      model, resolution, reference, enabled, model_multiplier, fixed_price, revision: revision.value,
    })
    tier.value = null
    notify('定价已更新')
    await load()
  } catch (e) {
    stale.value = e.status === 409
    saveError.value = stale.value ? '价表或接入设置已变化，请刷新后重新编辑。' : e.message
  } finally {
    saving.value = false
  }
}
onMounted(load)
</script>

<template>
  <section class="panel">
    <div class="section-title row between">
      <h2>{{ admin ? '模型定价' : '可用模型与价格' }}</h2>
      <div class="row">
        <button v-if="admin" @click="$emit('settings')">接入设置</button>
        <button class="icon" :disabled="loading" aria-label="刷新价表" @click="load"><RefreshCw /></button>
      </div>
    </div>
    <div class="filters">
      <label class="search"
        ><Search /><input v-model="model" aria-label="搜索模型" type="search" placeholder="搜索模型"
      /></label>
      <select v-model="res" aria-label="分辨率">
        <option value="">全部分辨率</option>
        <option v-for="r in new Set(prices.map((p) => p.resolution))" :key="r">{{ r }}</option>
      </select>
      <select v-model="reference" aria-label="参考视频">
        <option value="">全部类型</option>
        <option value="false">普通生成</option>
        <option value="true">含参考视频</option>
      </select>
    </div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-else-if="loading" class="blank">正在加载价表…</p>
    <Blank
      v-else-if="!filtered.length"
      :title="prices.length ? '没有匹配的价格档位' : '暂时没有可用模型'"
      :hint="
        prices.length
          ? '试试其他筛选条件。'
          : admin
            ? '请在接入设置中检查模型授权、价表同步结果和采购倍率。'
            : '请稍后刷新，或联系站长确认开放时间。'
      "
    />
    <div v-else class="scroll">
      <table class="compact">
        <thead>
          <tr>
            <th>模型</th>
            <th>分辨率</th>
            <th v-if="!admin">适用时长</th>
            <th>计价类型</th>
            <template v-if="admin"
              ><th>公开基准价</th>
              <th>预计采购价</th></template
            >
            <th>本站售价</th>
            <template v-if="admin"
              ><th>销售规则</th>
              <th>状态</th>
              <th>操作</th></template
            >
          </tr>
        </thead>
        <tbody>
          <tr v-for="p in filtered" :key="JSON.stringify([p.model, p.resolution, p.reference])">
            <td data-label="模型">
              <b>{{ p.model }}</b>
            </td>
            <td data-label="分辨率">{{ p.resolution }}</td>
            <td v-if="!admin" data-label="适用时长">{{ p.duration || '—' }}</td>
            <td data-label="计价类型">{{ p.reference ? '含参考视频' : '普通生成' }}</td>
            <template v-if="admin"
              ><td data-label="公开基准价">{{ money(p.base_price) }}/{{ unit(p) }}</td>
              <td data-label="预计采购价">{{ money(p.cost) }}/{{ unit(p) }}</td></template
            >
            <td data-label="本站售价">
              <b>{{ money(p.price) }}</b
              >/{{ unit(p) }}
            </td>
            <template v-if="admin">
              <td data-label="销售规则">
                {{
                  p.fixed_price
                    ? '固定售价'
                    : p.model_multiplier
                      ? '模型 × ' + p.model_multiplier
                      : '全局倍率'
                }}
              </td>
              <td class="break" data-label="状态">
                <span class="badge" :class="{ active: p.enabled && !p.reason }">{{
                  !p.enabled ? '已停用' : p.reason ? '暂停' : '已启用'
                }}</span
                ><small v-if="p.reason">{{ p.reason }}</small>
              </td>
              <td class="action-cell">
                <button class="link" :disabled="stale" @click="edit(p)">编辑</button>
              </td>
            </template>
          </tr>
        </tbody>
      </table>
    </div>
    <div class="footnote">
      以美元计价。{{
        admin ? '采购价为估算值，售价低于采购价的档位将暂停。' : '视频编辑和延长按含参考视频的档位计费。'
      }}
    </div>
  </section>
  <Modal v-if="tier" title="编辑定价" :lock="saving" @close="stale ? load() : (tier = null)">
    <form class="stack" @submit.prevent="save">
      <h3>{{ tier.model }} · {{ tier.resolution }} · {{ tier.reference ? '含参考视频' : '普通生成' }}</h3>
      <p>预计采购价 {{ money(tier.cost) }}/{{ unit(tier) }}</p>
      <label
        >模型倍率<input
          v-model.trim="tier.model_multiplier"
          inputmode="decimal"
          placeholder="使用全局倍率"
        /><small>修改将影响此模型的所有档位。留空清除模型倍率。</small></label
      >
      <label
        >固定售价（美元/{{ unit(tier) }}）<input
          v-model.trim="tier.fixed_price"
          inputmode="decimal"
          placeholder="使用倍率定价"
        /><small>仅对当前档位生效，优先于倍率定价。留空清除固定售价。</small></label
      >
      <label class="check"><input v-model="tier.enabled" type="checkbox" />允许销售当前档位</label>
      <p v-if="saveError" class="error" role="alert">{{ saveError }}</p>
      <button v-if="stale" type="button" @click="load">放弃修改并刷新价表</button>
      <button class="primary" :disabled="saving || stale">保存定价</button>
    </form>
  </Modal>
</template>
