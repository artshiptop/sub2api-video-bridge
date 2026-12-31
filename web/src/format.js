// 路径来自当前部署位置，避免把短会话和媒体请求发往其他域名。
export function panelLocation(pathname) {
  const match = pathname.match(/^(.*)\/(dashboard|admin)\/?$/)
  if (!match || match[1].startsWith('//')) throw new Error('请从本站的视频菜单进入。')
  return { prefix: match[1], admin: match[2] === 'admin' }
}

// 金额全程保留服务端十进制精度，包括小于美分的单价。
export function money(value) {
  const parts = String(value ?? '').match(/^(-?)(\d+)(?:\.(\d+))?$/)
  if (!parts) return '—'
  const fraction = (parts[3] ?? '').replace(/0+$/, '').padEnd(2, '0')
  return parts[1] + '$' + parts[2].replace(/\B(?=(\d{3})+(?!\d))/g, ',') + '.' + fraction
}

export function dateText(value) {
  if (!value) return '—'
  const d = new Date(value)
  if (!Number.isFinite(d.getTime())) return '—'
  return d.toLocaleString('sv-SE', { hour12: false })
}

export const states = {
  submitting: '提交中',
  queued: '排队中',
  in_progress: '生成中',
  completed: '已完成',
  failed: '生成失败',
}
export const payments = {
  pending: '待扣款',
  debited: '已扣款',
  rejected: '未扣款',
  refunding: '退款中',
  refunded: '已退款',
  debit_review: '扣款待核实',
  refund_review: '退款待核实',
}
export const entryStates = { pending: '处理中', confirmed: '已确认', review: '待核实', rejected: '未执行' }
export const unit = (tier) => (tier.unit === 'second' ? '秒' : '条')
export const review = (order) => ['debit_review', 'refund_review'].includes(order.payment)
export const playable = (order) => order.status === 'completed' && order.payment === 'debited'

export function filtersQuery(filters, offset, limit) {
  const params = new URLSearchParams({ limit, offset })
  for (const [field, raw] of Object.entries(filters)) {
    const value = String(raw ?? '').trim()
    if (!value) continue
    if (field === 'from' || field === 'to') {
      // 日期选择器两端均含当天。数据库结束时间不含边界，使用本地次日零点。
      const date = new Date(value + 'T00:00:00')
      if (field === 'to') date.setDate(date.getDate() + 1)
      params.set(field, date.toISOString())
    } else params.set(field, value)
  }
  return params.toString()
}
