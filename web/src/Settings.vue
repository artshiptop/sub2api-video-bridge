<script setup>
import { reactive, ref, onMounted, computed } from 'vue'
import { RefreshCw, ArrowRight } from '@lucide/vue'
import { api, notify } from './api.js'
import { dateText } from './format.js'

defineEmits(['prices'])
const data = ref(null)
const form = reactive({})
const busy = ref(false)
const stale = ref(false)
const error = ref('')
const saved = ref({})
const unchanged = computed(() => Object.entries(form).every(([key, val]) => val === saved.value[key]))
const validMultipliers = computed(() =>
  [form.purchase_multiplier, form.sale_multiplier].every((value) => /[1-9]/.test(value)),
)
const fresh = computed(
  () => data.value?.last_sync && Date.now() - Date.parse(data.value.last_sync) < 86400000,
)
const accepting = computed(() => data.value.enabled && fresh.value && data.value.sellable_count > 0)
const canOpen = computed(
  () =>
    form.rebate_safe &&
    fresh.value &&
    !form.artship_key &&
    data.value.has_artship_key &&
    data.value.has_admin_key,
)
async function load() {
  busy.value = true
  error.value = ''
  try {
    data.value = await api('/admin/settings')
    const { sale_multiplier, purchase_multiplier, enabled, rebate_safe } = data.value
    Object.assign(form, {
      sale_multiplier,
      purchase_multiplier: purchase_multiplier === '0' ? '' : purchase_multiplier,
      enabled,
      rebate_safe,
      artship_key: '',
      admin_key: '',
    })
    saved.value = { ...form }
    stale.value = false
  } catch (e) {
    error.value = e.message
    stale.value = true
  } finally {
    busy.value = false
  }
}
async function save(sync = false) {
  if (busy.value || stale.value) return
  busy.value = true
  error.value = ''
  try {
    if (!sync && !unchanged.value && !validMultipliers.value) {
      error.value = '采购倍率和销售倍率均需大于零，最多保留 8 位小数。'
      return
    }
    if (sync) await api('/admin/sync', {})
    else {
      await api('/admin/settings', { ...form, revision: data.value.revision })
      form.artship_key = form.admin_key = ''
    }
    notify(sync ? '模型与价表已同步' : '接入设置已保存')
    await load()
  } catch (e) {
    stale.value = e.status === 409
    error.value = e.message
  } finally {
    busy.value = false
  }
}
onMounted(load)
</script>

<template>
  <form v-if="data" class="settings" autocomplete="off" @submit.prevent="save()">
    <fieldset class="panel inset stack" :disabled="busy">
      <h2>连接与定价</h2>
      <p>先保存密钥和倍率，再同步价表。已保存的密钥留空即可保留。</p>
      <label
        >Artship 渠道 Key
        <input
          v-model.trim="form.artship_key"
          type="password"
          autocomplete="new-password"
          :required="!data.has_artship_key"
          :placeholder="data.has_artship_key ? '已配置，输入新 Key 可替换' : '输入渠道 Key'"
          @input="form.enabled = false"
        />
      </label>
      <label
        >Sub2API 专用管理密钥
        <input
          v-model.trim="form.admin_key"
          type="password"
          autocomplete="new-password"
          :required="!data.has_admin_key"
          :placeholder="data.has_admin_key ? '已配置，输入新密钥可替换' : '输入本站管理密钥'"
        />
        <small
          >仅授予 users.balance.read 和 users.balance.write。这两项权限覆盖全站用户，请妥善保管。</small
        >
      </label>
      <div class="pair">
        <label
          >采购倍率<input
            v-model.trim="form.purchase_multiplier"
            required
            inputmode="decimal"
            pattern="[0-9]{1,7}([.][0-9]{1,8})?"
            placeholder="核对渠道后填写"
        /></label>
        <label
          >全局销售倍率<input
            v-model.trim="form.sale_multiplier"
            required
            inputmode="decimal"
            pattern="[0-9]{1,7}([.][0-9]{1,8})?"
            placeholder="输入销售倍率"
        /></label>
      </div>
      <p>
        预计采购价为公开基准价乘原渠道采购倍率。默认售价为预计采购价乘全局销售倍率。调整前请核对实际采购账单。
      </p>
    </fieldset>
    <div class="stack">
      <fieldset class="panel inset stack" :disabled="busy">
        <h2>模型与价表</h2>
        <p>可售档位 {{ data.sellable_count }} 个</p>
        <p v-if="data.sellable_count === 0" class="warn">
          暂无可售档位，请检查模型授权、价表、倍率和档位开关。
        </p>
        <p>{{ data.last_sync ? '上次同步 ' + dateText(data.last_sync) : '尚未同步' }}</p>
        <p v-if="data.last_sync && !fresh" class="warn">价表已超过 24 小时未更新，请先同步后再接单。</p>
        <p v-if="data.sync_error" class="error">{{ data.sync_error }}</p>
        <div class="row wrap">
          <button type="button" :disabled="stale || !data.has_artship_key || !unchanged" @click="save(true)">
            <RefreshCw />立即同步
          </button>
          <button type="button" class="link" :disabled="!unchanged" @click="$emit('prices')">
            查看定价<ArrowRight />
          </button>
        </div>
        <small v-if="!unchanged">保存当前修改后可同步或查看定价。</small>
      </fieldset>
      <fieldset class="panel inset stack" :disabled="busy">
        <h2 class="row between">
          接单状态<span class="badge" :class="{ active: accepting }">{{
            accepting ? '接单中' : '已暂停'
          }}</span>
        </h2>
        <p class="warn">退款会向原站钱包加款。如果开启管理员充值返佣，退款可能额外发放佣金。</p>
        <label class="check"
          ><input
            v-model="form.rebate_safe"
            type="checkbox"
            @change="!form.rebate_safe && (form.enabled = false)"
          />我已排除管理员充值返佣风险</label
        >
        <label class="check"
          ><input
            v-model="form.enabled"
            type="checkbox"
            :disabled="!form.enabled && !canOpen"
          />允许全站用户提交视频任务</label
        >
        <small>暂停接单后，旧订单仍会结算。更换渠道 Key 后请重新同步价格。</small>
        <p v-if="error" class="error" role="alert">{{ error }}</p>
        <button v-if="stale" type="button" @click="load">放弃修改并刷新设置</button>
        <button class="primary" :disabled="stale || unchanged || (form.enabled && !canOpen)">
          {{ busy ? '处理中…' : '保存设置' }}
        </button>
      </fieldset>
    </div>
  </form>
  <p v-else-if="error" class="error" role="alert">{{ error }} <button @click="load">重新加载</button></p>
  <p v-else-if="!data" class="blank">正在加载接入设置…</p>
</template>
