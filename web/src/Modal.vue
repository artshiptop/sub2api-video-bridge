<script setup>
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { X } from '@lucide/vue'

const props = defineProps({ title: String, wide: Boolean, lock: Boolean })
const emit = defineEmits(['close'])
const dialog = ref(null)
function close() {
  if (!props.lock) emit('close')
}
onMounted(() => dialog.value.showModal())
onBeforeUnmount(() => dialog.value.close())
</script>

<template>
  <dialog ref="dialog" :class="{ wide }" :aria-label="title" @cancel.prevent="close">
    <header class="row between">
      <h2>{{ title }}</h2>
      <button class="icon" aria-label="关闭" :disabled="lock" @click="close"><X /></button>
    </header>
    <div class="modal-body"><slot /></div>
  </dialog>
</template>
