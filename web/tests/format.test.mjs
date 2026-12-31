import { test } from 'node:test'
import assert from 'node:assert/strict'
import { filtersQuery, money, panelLocation, playable, review } from '../src/format.js'

test('子路径及独立域名均按页面路径生成 API 前缀', () => {
  assert.deepEqual(panelLocation('/video/dashboard'), { prefix: '/video', admin: false })
  assert.deepEqual(panelLocation('/admin'), { prefix: '', admin: true })
  assert.throws(() => panelLocation('//external/admin'))
})
test('金额保留原始十进制精度并区分缺失值', () => {
  assert.equal(money('0.00000001'), '$0.00000001')
  assert.equal(money('-1000.50000000'), '-$1,000.50')
  assert.equal(money('0'), '$0.00')
  assert.equal(money(null), '—')
})
test('结束日期不漏掉当日晚间任务，空条件不进入请求', () => {
  const q = new URLSearchParams(
    filtersQuery(
      { from: '2026-03-01', to: '2026-03-31', user_id: '', id: 'a+b', status: undefined },
      20,
      20,
    ),
  )
  assert.equal(q.get('to'), new Date(2026, 3, 1).toISOString())
  assert.equal(q.get('from'), new Date(2026, 2, 1).toISOString())
  assert.equal(q.has('status'), false)
  assert.equal(q.get('id'), 'a+b')
})
test('播放需要扣款已确认且任务已完成', () => {
  assert.equal(playable({ status: 'completed', payment: 'debited' }), true)
  assert.equal(playable({ status: 'completed', payment: 'refunded' }), false)
  assert.equal(playable({ status: 'failed', payment: 'debited' }), false)
  assert.equal(review({ payment: 'refund_review' }), true)
  assert.equal(review({ payment: 'refunded' }), false)
})
