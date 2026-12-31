<script setup>
import { ref, onMounted, computed } from 'vue'
import { Copy, Plus, SquareTerminal, KeyRound } from '@lucide/vue'
import { api, copy, notify } from './api.js'
import { dateText } from './format.js'
import Modal from './Modal.vue'

const props = defineProps({ base: String })
const keys = ref([])
const name = ref('')
const secret = ref('')
const modal = ref('')
const selected = ref(null)
const busy = ref(false)
const error = ref('')
const loading = ref(true)
const modalError = ref('')
const labels = { active: '使用中', revoked: '已撤销', disabled: '已停用' }
const example = computed(() => `curl "${props.base}/v1/models" -H "Authorization: Bearer <视频 Key>"`)
async function load() {
  error.value = ''
  try {
    keys.value = (await api('/keys')).items ?? []
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}
function close() {
  secret.value = ''
  name.value = ''
  modal.value = ''
  modalError.value = ''
}
function askRevoke(key) {
  selected.value = key
  modal.value = '撤销视频 Key'
}
async function create() {
  if (busy.value || !name.value.trim()) return
  busy.value = true
  modalError.value = ''
  try {
    const data = await api('/keys', { name: name.value.trim() })
    secret.value = data.key
    modal.value = '保存视频 Key'
    await load()
  } catch (e) {
    modalError.value = e.message
  } finally {
    busy.value = false
  }
}
async function reveal(key) {
  if (busy.value || key.status === 'revoked') return
  busy.value = true
  error.value = ''
  try {
    const data = await api('/keys/' + key.id + '/reveal', {})
    await copy(data.key)
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}
async function update(key, status) {
  if (busy.value) return
  busy.value = true
  try {
    await api('/keys/' + key.id, { status })
    notify('视频 Key 状态已更新')
    close()
    await load()
  } catch (e) {
    if (modal.value) modalError.value = e.message
    else error.value = e.message
  } finally {
    busy.value = false
  }
}
onMounted(load)
</script>

<template>
  <section class="panel">
    <div class="section-title row between">
      <h2>我的视频 Key</h2>
      <button class="primary" :disabled="busy || loading" @click="modal = '创建视频 Key'">
        <Plus />创建视频 Key
      </button>
    </div>
    <p v-if="error" class="error" role="alert">{{ error }} <button @click="load">刷新</button></p>
    <div v-else-if="!loading && !keys.length" class="blank">
      <KeyRound />
      <h3>还没有视频 Key</h3>
      <p>创建后即可通过 API 提交视频任务，费用从本站钱包扣除。</p>
    </div>
    <div v-else class="scroll">
      <table class="compact">
        <thead>
          <tr>
            <th>名称</th>
            <th>前缀</th>
            <th>状态</th>
            <th>创建时间</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="key in keys" :key="key.id">
            <td class="break" data-label="名称">{{ key.name }}</td>
            <td data-label="前缀">
              <code>{{ key.prefix }}…</code>
            </td>
            <td data-label="状态">
              <span class="badge" :class="key.status">{{ labels[key.status] }}</span>
            </td>
            <td data-label="创建时间">{{ dateText(key.created_at) }}</td>
            <td class="action-cell">
              <template v-if="key.status !== 'revoked'">
                <button
                  v-if="key.recoverable !== false"
                  class="link"
                  :disabled="busy"
                  @click="reveal(key)"
                >复制 Key</button>
                <span v-else class="muted">需重建</span>
                <button
                  class="link"
                  :disabled="busy"
                  @click="update(key, key.status === 'active' ? 'disabled' : 'active')"
                >
                  {{ key.status === 'active' ? '停用' : '启用' }}
                </button>
                <button class="link danger" :disabled="busy" @click="askRevoke(key)">
                  撤销
                </button> </template
              ><span v-else>—</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
  <section class="panel inset stack">
    <h2 class="row"><SquareTerminal />API 接入</h2>
    <div
      v-for="[label, text] in [
        ['Base URL', base],
        ['方舟 SDK Base URL', base + '/seedance-relay/api/v3'],
        ['查询可用模型', example],
      ]"
      :key="label"
    >
      <p>{{ label }}</p>
      <div class="snippet row between">
        <code>{{ text }}</code
        ><button class="icon" :aria-label="'复制' + label" @click="copy(text)"><Copy /></button>
      </div>
    </div>
    <p>
      请求头使用 Bearer 视频 Key。创建任务用 POST /v1/videos，查询任务用 GET
      /v1/videos/{id}。取片时也要带上同一把 Key。
    </p>
  </section>
  <Modal v-if="modal" :title="modal" :lock="busy" @close="close">
    <form v-if="modal === '创建视频 Key'" class="stack" @submit.prevent="create">
      <label
        >名称<input
          v-model="name"
          required
          maxlength="64"
          placeholder="例如，项目名称"
          autocomplete="off"
          autofocus
      /></label>
      <button class="primary" :disabled="busy || !name.trim()">创建</button>
    </form>
    <div v-else-if="secret" class="stack">
      <p class="warn">视频 Key 已加密保存，之后也可以在列表中随时复制。请勿把 Key 发给无关人员。</p>
      <div class="snippet row">
        <code>{{ secret }}</code
        ><button class="icon" aria-label="复制视频 Key" @click="copy(secret)"><Copy /></button>
      </div>
      <button class="primary" :disabled="busy" @click="close">我已保存</button>
    </div>
    <div v-else class="stack">
      <p class="warn">
        撤销后「{{ selected.name }}」将永久失效，无法再通过该 Key
        查单和下载。已提交的任务仍会结算，历史结果可在视频中心查看。
      </p>
      <button class="destructive" :disabled="busy" @click="update(selected, 'revoked')">确认撤销</button>
    </div>
    <p v-if="modalError" class="error" role="alert">{{ modalError }}</p>
  </Modal>
</template>
