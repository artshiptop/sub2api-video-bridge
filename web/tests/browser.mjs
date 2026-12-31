// 仅供本地界面回归。拦截所有请求，使用显式测试数据，不连接原站或视频渠道。
import { createServer } from 'node:http'
import { chromium } from 'playwright'
import assert from 'node:assert/strict'
import { readFileSync, mkdirSync } from 'node:fs'
import { join } from 'node:path'

const capture = process.argv.includes('--capture')
if (capture) mkdirSync('node_modules/.screenshots', { recursive: true })
const pathIndex = process.argv.indexOf('--mp4')
const video = pathIndex === -1 ? null : readFileSync(process.argv[pathIndex + 1])
let mediaStatus = video ? 200 : 410
const mediaChecks = []
const upstreamID = 'task_' + 'a'.repeat(64)
const browser = await chromium.launch({ channel: 'chrome' })
const page = await browser.newPage({ viewport: { width: 1300, height: 820 } })
page.setDefaultTimeout(5000)
const errors = [],
  calls = []
page.on('pageerror', (e) => errors.push(e.message))
const now = '2026-12-12T00:00:00Z'
const media = createServer((req, res) => {
  if (!video || !req.url.endsWith('/content')) return res.writeHead(404).end()
  const range = req.headers.range
  const start = Number(range?.match(/bytes=(\d+)/)?.[1] || 0)
  res.writeHead(range ? 206 : 200, {
    'content-type': 'video/mp4',
    'content-length': video.length - start,
    'accept-ranges': 'bytes',
    ...(range ? { 'content-range': 'bytes ' + start + '-' + (video.length - 1) + '/' + video.length } : {}),
  })
  res.end(video.subarray(start))
})
await new Promise((resolve) => media.listen(0, '127.0.0.1', resolve))
const prefix = 'http://127.0.0.1:' + media.address().port
let session = 'user'
let base = '/video'
const orders = [
  ['seedance-2.5', 'completed', 'debited'],
  ['seedance-2.0', 'in_progress', 'debited'],
  ['kling4.5', 'failed', 'refunded'],
  ['seedance-2.5', 'failed', 'refund_review'],
  ['seedance-2.0', 'failed', 'refunding'],
].map(([model, status, payment], index) => ({
  model,
  status,
  payment,
  review_version: 11,
  user_id: 2,
  key_id: 10,
  id: 'task_local_test_0000' + index,
  ...(index === 2 ? {
    error_code: 'image_copyright',
    error_type: 'artship_video_error',
    message: 'The image may contain copyrighted material. Try different image.',
  } : {}),
  resolution: '720p',
  seconds: 5,
  reference: index === 2,
  progress: status === 'in_progress' ? 67 : 100,
  amount: '2.5',
  refunded: index === 2 ? '2.5' : '0',
  net: index === 2 ? '0' : '2.5',
  cost: '1.5',
  created_at: now,
  updated_at: now,
  events: [
    {
      operation: 'subtract',
      status: 'confirmed',
      amount: '2.5',
      ref: 'fixture-ref-' + index,
      created_at: now,
    },
  ],
}))
const keys = [{ id: 10, name: '视频测试', prefix: 'test', status: 'active', created_at: now, secret: 'fixture-existing-key' }]
const prices = [
  {
    model: 'seedance-2.5',
    resolution: '720p',
    unit: 'second',
    duration: '4–30 秒',
    reference: false,
    price: '0.5',
    cost: '0.3',
    base_price: '0.3',
    fixed_price: '',
    model_multiplier: '',
    enabled: true,
    reason: '',
  },
]
const settings = {
  revision: 1,
  sellable_count: 0,
  has_admin_key: true,
  has_artship_key: true,
  purchase_multiplier: '1',
  sale_multiplier: '2',
  rebate_safe: true,
  enabled: true,
  last_sync: new Date().toISOString(),
  sync_error: '',
}
await page.route('**/*', async (route) => {
  const req = route.request(),
    url = new URL(req.url()),
    path = url.pathname.slice(base.length)
  assert.equal(url.origin, prefix)
  if (['/admin', '/dashboard'].includes(path)) return route.fulfill({ path: 'dist/index.html' })
  if (/^\/assets\/[\w.-]+$/.test(path)) return route.fulfill({ path: join('dist', path) })
  if (path.endsWith('/content')) {
    const mediaPath = session === 'admin' ? '/api/admin/orders/' : '/v1/videos/'
    assert.equal(path, mediaPath + orders[0].id + '/content')
    if (mediaStatus === 200) return route.continue()
    if (req.method() === 'HEAD') mediaChecks.push(mediaStatus)
    return route.fulfill({ status: mediaStatus })
  }
  const post = req.method() === 'POST'
  if (post) assert.equal(req.headers()['x-video-bridge'], '1')
  const body = post ? req.postDataJSON() : null
  calls.push({ path, body })
  let json
  if (session === 'expired') return route.fulfill({ status: 401, json: { error: { message: '登录失效' } } })
  if (path === '/api/me') json = { id: 2, role: session, balance: '8.00', public_url: prefix + base }
  else if (path === '/api/logout' && post) {
    assert.deepEqual(body, {})
    session = 'expired'
    json = { ok: true }
  } else if (/^\/api\/keys\/\d+\/reveal$/.test(path) && post) {
    const item = keys.find((k) => k.id === +path.split('/')[3])
    if (!item || item.status === 'revoked') return route.fulfill({ status: 409, json: { error: { message: '已撤销的视频 Key 无法查看' } } })
    json = { key: item.secret }
  } else if (path === '/api/keys' && post) {
    keys.push({ id: 11, name: body.name, prefix: 'test', created_at: now, status: 'active' })
    keys.at(-1).secret = 'fixture-created-key'
    json = { key: keys.at(-1).secret }
  } else if (path === '/api/keys') json = { items: keys }
  else if (path.startsWith('/api/keys/')) {
    keys.find((k) => k.id === +path.split('/').pop()).status = body.status
    json = { ok: true }
  } else if (path.endsWith('/orders')) {
    const task = url.searchParams.get('task_id')
    const items = orders
      .map((o, i) => (path === '/api/admin/orders' ? { ...o, upstream_id: i === 0 ? upstreamID : '' } : o))
      .filter(
        (o) =>
          (!task || task === o.id || task === o.upstream_id) &&
          (!url.searchParams.get('review') || o.payment.endsWith('_review')) &&
          (!url.searchParams.get('id') || o.id === url.searchParams.get('id')),
      )
    json = { items, total: items.length }
  } else if (path.endsWith('/prices')) {
    if (post && body.revision !== settings.revision) return route.fulfill({ status: 409, json: {} })
    if (post) settings.revision++
    json = post ? { ok: true } : { items: prices, revision: settings.revision }
  }
  else if (path === '/api/admin/summary')
    json = { count: orders.length, revenue: '7.5', profit: '3', cost: '4.5', reviews: 1 }
  else if (path === '/api/admin/settings') {
    if (post) {
      if (body.revision !== settings.revision) return route.fulfill({ status: 409, json: { error: { message: '状态已改变，请刷新后重试' } } })
      settings.revision++
      for (const k of ['enabled', 'rebate_safe', 'purchase_multiplier', 'sale_multiplier'])
        settings[k] = body[k]
      if (body.artship_key) settings.has_artship_key = true
      if (body.admin_key) settings.has_admin_key = true
    }
    json = post ? { ok: true } : settings
  } else if (path.endsWith('/reconcile')) {
    if (body.review_version !== orders[3].review_version || body.payment !== orders[3].payment)
      return route.fulfill({ status: 409, json: { error: { message: '状态已改变，请刷新后重试' } } })
    if (body.action !== 'check')
      Object.assign(orders[3], { payment: 'refunded', refunded: '2.5', net: '0' })
    json = { ok: true }
  } else if (path === '/api/admin/sync') {
    settings.revision++
    settings.sellable_count = 1
    settings.last_sync = new Date().toISOString()
    json = { ok: true }
  } else throw Error('未定义的测试请求 ' + path)
  await route.fulfill({ json })
})
const button = (name) => page.getByRole('button', { name, exact: true }).first()
const click = (name) => button(name).click()
const visible = (text) => page.getByText(text, { exact: true }).filter({ visible: true }).first().waitFor()
const shot = async (title) => {
  assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
  if (capture)
    await page.screenshot({ path: 'node_modules/.screenshots/' + title + '.png', fullPage: true })
}
async function checkPlayback() {
  await page.locator('video').evaluate(async (v) => {
    v.muted = true
    await v.play()
    v.currentTime = 2
  })
  await page.waitForFunction(() => document.querySelector('video')?.currentTime > 2.1)
  const [dl] = await Promise.all([page.waitForEvent('download'), page.getByText('下载成片').click()])
  assert.ok(readFileSync(await dl.path()).equals(video))
}
try {
  await page.goto(prefix + base + '/dashboard')
  await visible('生成中 67%')
  await shot('dashboard')
  await click('详情')
  await visible('资金流水')
  assert.equal(await button('复制上游 Task ID').count(), 0)
  if (video) {
    await checkPlayback()
    await shot('playback')
  } else {
    await visible('成片已过期，无法继续播放或下载。')
    assert.equal(await page.getByText('下载成片').count(), 0)
    assert.equal(await button('重新加载成片').count(), 0)
    await click('关闭')
    mediaStatus = 502
    await click('详情')
    await visible('视频渠道暂时不可用，请稍后重试。')
    mediaStatus = 401
    await click('重新加载成片')
    await visible('登录已失效')
    assert.deepEqual(mediaChecks, [410, 502, 401])
    await page.reload()
  }
  if (video) await click('关闭')
  await click('消费记录')
  await visible('已退款')
  const pending = page.getByRole('row').filter({ hasText: '退款中' })
  assert.equal(await pending.locator('[data-label="已退"]').innerText(), '—')
  await pending.getByRole('button', { name: '详情' }).click()
  assert.equal(await page.getByRole('dialog').getByText(/已退/).count(), 0)
  await click('关闭')
  await page.getByRole('row').filter({ hasText: '已退款' }).getByRole('button', { name: '详情' }).click()
  await visible('已退 $2.50')
  await visible(orders[2].message)
  await visible(orders[2].error_code)
  await visible(orders[2].error_type)
  await click('关闭')
  await click('模型与价格')
  await visible('普通生成')
  await visible('适用时长')
  await visible('4–30 秒')
  await click('视频 Key')
  await click('创建视频 Key')
  await page.getByPlaceholder('例如，项目名称').fill('回归')
  await click('创建')
  await visible('fixture-created-key')
  await click('我已保存')
  assert.equal(await page.getByText('fixture-created-key').count(), 0)
  await page.getByRole('row').filter({ hasText: '回归' }).getByRole('button', { name: '复制 Key' }).click()
  await visible('已复制到剪贴板')
  await click('停用')
  await visible('已停用')
  await click('启用')
  await click('撤销')
  await click('确认撤销')
  await visible('已撤销')
  await page.setViewportSize({ width: 375, height: 812 })
  await shot('keys-mobile')
  await click('视频任务')
  await visible('生成中 67%')
  await shot('dashboard-mobile')
  await click('筛选')
  await shot('filters-mobile')
  await click('退出视频中心')
  await visible('已退出视频中心')
  assert.equal(await page.locator('nav, table, .identity').count(), 0)
  assert.equal(session, 'expired')
  session = 'user'
  await page.goto(prefix + base + '/admin')
  await visible('仅管理员可以进入')
  base = ''
  session = 'admin'
  mediaStatus = video ? 200 : 410
  await page.goto(prefix + '/admin')
  await visible('生成中 67%')
  const taskInput = page.getByPlaceholder('输入本站或上游 Task ID')
  await taskInput.fill(upstreamID)
  await click('查询')
  await visible('共 1 笔')
  await click('详情')
  await visible('本站 Task ID')
  await visible(upstreamID)
  await page.evaluate(() => {
    navigator.clipboard.writeText = async (value) => { window.testCopy = value }
  })
  await click('复制上游 Task ID')
  assert.equal(await page.evaluate(() => window.testCopy), upstreamID)
  await click('复制任务号')
  assert.equal(await page.evaluate(() => window.testCopy), orders[0].id)
  if (video) await checkPlayback()
  else {
    await visible('成片已过期，无法继续播放或下载。')
    assert.equal(mediaChecks.at(-1), 410)
  }
  await shot('admin-detail-mobile')
  assert.ok(await page.locator('dialog').evaluate((el) => el.scrollWidth <= el.clientWidth))
  await click('关闭')
  await taskInput.fill(orders[2].id)
  await click('查询')
  await visible(orders[2].id)
  await click('详情')
  await visible('尚未获得（可能尚未受理或上游拒绝）')
  await visible(orders[2].message)
  await click('复制错误信息')
  assert.equal(await page.evaluate(() => window.testCopy),
    [orders[2].error_code, orders[2].error_type, orders[2].message].join('\n'))
  await shot('admin-error-mobile')
  assert.equal(await page.locator('video').count(), 0)
  assert.equal(await button('复制上游 Task ID').count(), 0)
  await click('关闭')
  await click('接入设置')
  await visible('连接与定价')
  await visible('可售档位 0 个')
  await visible('已暂停')
  await visible('暂无可售档位，请检查模型授权、价表、倍率和档位开关。')
  assert.equal(await page.getByText('接单中').count(), 0)
  await shot('settings-mobile')
  await click('立即同步')
  await visible('模型与价表已同步')
  await visible('可售档位 1 个')
  await visible('接单中')
  await page.getByLabel('全局销售倍率').fill('1.7')
  settings.revision++
  await click('保存设置')
  await visible('状态已改变，请刷新后重试')
  assert.ok(await button('保存设置').isDisabled())
  await click('放弃修改并刷新设置')
  await page.getByLabel('全局销售倍率').fill('1.6')
  await click('保存设置')
  await visible('接入设置已保存')
  assert.equal(settings.sale_multiplier, '1.6')
  await page.setViewportSize({ width: 1200, height: 860 })
  await shot('settings')
  await click('模型定价')
  await click('编辑')
  settings.revision++
  await page.getByLabel('模型倍率').fill('1.9')
  await click('保存定价')
  await visible('价表或接入设置已变化，请刷新后重新编辑。')
  assert.ok(await button('保存定价').isDisabled())
  await click('放弃修改并刷新价表')
  await click('编辑')
  await page.getByLabel('模型倍率').fill('1.7')
  await click('保存定价')
  await visible('定价已更新')
  assert.deepEqual(
    calls.filter((x) => x.body && ['/api/admin/settings', '/api/admin/prices'].includes(x.path))
      .map((x) => x.body.revision),
    [2, 3, 4, 5],
  )
  await click('异常订单')
  await click('核实')
  await click('核查原站流水')
  await visible('仍待核实，请核对原站流水。')
  await page.getByLabel('人工核实结果').selectOption('confirm')
  assert.equal(await button('确认提交核实结果').isDisabled(), true)
  await page.getByLabel('凭证说明').fill('测试凭证')
  // 模拟另一位管理员已操作，同一支付状态下也不能把旧结论用于新版本。
  orders[3].review_version++
  await click('确认提交核实结果')
  await visible('状态已改变，请刷新后重试')
  assert.ok(await button('确认提交核实结果').isDisabled())
  await click('刷新详情')
  await page.getByLabel('人工核实结果').selectOption('confirm')
  assert.equal(await page.getByLabel('凭证说明').inputValue(), '')
  await page.getByLabel('凭证说明').fill('新凭证')
  await click('确认提交核实结果')
  await visible('订单状态已更新')
  await click('关闭')
  await visible('暂无异常订单')
  assert.deepEqual(calls.filter((x) => x.path.endsWith('/reconcile')).map((x) => x.body), [
    { action: 'check', reason: '', review_version: 11, payment: 'refund_review' },
    { action: 'confirm', reason: '测试凭证', review_version: 11, payment: 'refund_review' },
    { action: 'confirm', reason: '新凭证', review_version: 12, payment: 'refund_review' },
  ])
  Object.assign(settings, {
    enabled: false,
    sellable_count: 0,
    rebate_safe: false,
    last_sync: null,
    has_artship_key: false,
    has_admin_key: false,
    purchase_multiplier: '0',
  })
  await click('接入设置')
  await visible('尚未同步')
  const enable = page.getByLabel('允许全站用户提交视频任务')
  assert.ok(await enable.isDisabled())
  await page.getByLabel('Artship 渠道 Key').fill('local-fixture')
  await page.getByLabel('Sub2API 专用管理密钥').fill('local-fixture')
  await page.getByLabel('采购倍率').fill('1')
  await click('保存设置')
  await visible('接入设置已保存')
  await click('立即同步')
  await visible('模型与价表已同步')
  await page.getByLabel('我已排除管理员充值返佣风险').check()
  await enable.check()
  await click('保存设置')
  await visible('接单中')
  assert.ok(settings.enabled)
  await click('退出视频管理')
  await visible('已退出视频管理')
  assert.equal(await page.locator('nav, form, .identity').count(), 0)
  assert.equal(session, 'expired')
  await page.reload()
  await visible('登录已失效')
  assert.deepEqual(errors, [])
  console.log(
    'PASS 用户和管理员页面、移动布局、退出与身份失效、密钥、定价及核账。媒体验证',
    video ? '播放、拖动及下载通过' : 'HEAD 识别过期（410）、渠道异常（502）和登录失效（401）通过',
  )
} finally {
  await browser.close()
  media.close()
}
