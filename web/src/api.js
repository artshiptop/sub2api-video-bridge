import { ref } from 'vue'
import { panelLocation } from './format.js'

export const { prefix, admin } = panelLocation(window.location.pathname)
export const expired = ref(false)
export const message = ref('')
let timeout
export function notify(text) {
  message.value = text
  clearTimeout(timeout)
  timeout = setTimeout(() => {
    message.value = ''
  }, 3600)
}

export async function copy(text) {
  try {
    await navigator.clipboard.writeText(text)
    notify('已复制到剪贴板')
  } catch {
    notify('浏览器未允许复制，请选中文字手动复制。')
  }
}

export async function api(path, body) {
  let response
  try {
    response = await fetch(prefix + '/api' + path, {
      method: body === undefined ? 'GET' : 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      headers: body === undefined ? {} : { 'Content-Type': 'application/json', 'X-Video-Bridge': '1' },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(path === '/admin/sync' ? 120000 : 30000),
    })
  } catch {
    // 写请求可能已经生效，不能把网络错误当作可以直接重试的明确失败。
    throw new Error(
      body === undefined
        ? '暂时无法连接本站，请检查网络后刷新。'
        : '未收到操作结果。请先刷新核对记录，再决定是否重试。',
    )
  }
  const data = await response.json().catch(() => null)
  if (response.status === 401) expired.value = true
  if (!response.ok || !data) {
    if (response.status === 403) throw new Error('权限不足或身份已变更，请从原站菜单重新进入。')
    const error = new Error(data?.error?.message || '本站未能处理请求，请稍后再试。')
    error.status = response.status
    throw error
  }
  return data
}
