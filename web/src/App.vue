<script setup>
import { ref, computed, onMounted } from 'vue'
import {
  Film,
  Wallet,
  Settings2,
  ReceiptText,
  KeyRound,
  TriangleAlert,
  ListVideo,
  LockKeyhole,
  LogOut,
  Tags,
} from '@lucide/vue'
import { api, admin, message, expired, notify } from './api.js'
import { money } from './format.js'
import Orders from './Orders.vue'
import Keys from './Keys.vue'
import Prices from './Prices.vue'
import Settings from './Settings.vue'

const user = ref(null)
const error = ref('')
const leaving = ref(false)
const signedOut = ref(false)
const denied = computed(() => user.value && admin && user.value.role !== 'admin')
const title = admin ? '视频管理' : '视频中心'
document.title = title
const tabs = admin
  ? [
      ['orders', '全站任务', ListVideo],
      ['review', '异常订单', TriangleAlert],
      ['prices', '模型定价', Tags],
      ['settings', '接入设置', Settings2],
    ]
  : [
      ['orders', '视频任务', ListVideo],
      ['keys', '视频 Key', KeyRound],
      ['prices', '模型与价格', Tags],
      ['ledger', '消费记录', ReceiptText],
    ]
const current = ref(tabs.find((t) => '#' + t[0] === location.hash)?.[0] || 'orders')
function change(id) {
  message.value = ''
  current.value = id
  history.replaceState(null, '', location.pathname + '#' + id)
}
async function load() {
  error.value = ''
  try {
    const profile = await api('/me')
    if (!signedOut.value) user.value = profile
  } catch (e) {
    error.value = e.message
  }
}
async function logout() {
  if (leaving.value) return
  leaving.value = true
  try {
    await api('/logout', {})
    signedOut.value = true
    user.value = null
    message.value = ''
  } catch (e) {
    notify(e.message)
  } finally {
    leaving.value = false
  }
}
onMounted(load)
</script>

<template>
  <main>
    <header class="heading row between">
      <h1 class="row">
        <span class="mark"><Film /></span>{{ title }}
      </h1>
      <div v-if="user && !expired && !denied" class="row identity">
        <template v-if="!admin"
          ><Wallet />钱包余额 <b>{{ money(user.balance) }}</b></template
        >
        <template v-else>管理员 {{ user.id }}</template>
        <button class="link" :disabled="leaving" @click="logout">
          <LogOut />退出{{ title }}
        </button>
      </div>
    </header>
    <section v-if="signedOut" class="panel blank" role="status">
      <LockKeyhole />
      <h2>已退出{{ title }}</h2>
      <p>如需继续使用，请从原站菜单重新进入。</p>
    </section>
    <section v-else-if="expired || denied || error" class="panel blank" role="alert">
      <LockKeyhole />
      <h2>{{ expired ? '登录已失效' : denied ? '仅管理员可以进入' : '暂时无法打开页面' }}</h2>
      <p>
        {{
          expired
            ? '请在原站登录，再从「' + title + '」菜单重新进入。'
            : denied
              ? '请使用原站管理员账号登录，或返回视频中心。'
              : error
        }}
      </p>
      <button v-if="error && !expired" @click="load">重新加载</button>
    </section>
    <template v-else-if="user">
      <nav aria-label="视频服务">
        <button
          v-for="[id, label, icon] in tabs"
          :key="id"
          :aria-current="current === id ? 'page' : undefined"
          @click="change(id)"
        >
          <component :is="icon" />{{ label }}
        </button>
      </nav>
      <Keys v-if="current === 'keys'" :base="user.public_url" />
      <Prices v-else-if="current === 'prices'" @settings="change('settings')" />
      <Settings v-else-if="current === 'settings'" @prices="change('prices')" />
      <Orders v-else :key="current" :mode="current" @navigate="change" @refresh="load" />
    </template>
    <p v-else class="blank" role="status">正在确认登录身份…</p>
    <div
      v-if="message && !expired && !signedOut"
      class="toast row"
      role="status"
      popover="manual"
      :ref="(el) => el?.showPopover?.()"
    >
      {{ message }}
    </div>
  </main>
</template>
