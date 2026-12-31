// Run with Playwright and Edge installed. The center runs on loopback with a
// disposable profile. Only dashboard snapshots and target actions are fixtures.
const { chromium } = require('playwright')
const { spawn } = require('node:child_process')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const net = require('node:net')
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const { once } = require('node:events')

const exe = path.resolve(process.argv[2] || 'dist/WCDog-Center.exe')
const output = path.dirname(exe)
const now = Math.floor(Date.now() / 1000)
const trend = Array.from({ length: 60 }, (_, i) => ({
  At: now - i * 60,
  CPU: Math.round(
    23 + 10 * Math.sin(i) + 7 * Math.cos(i / 2) + (i > 16 && i < 22 ? 36 : 0),
  ),
  Memory: Math.round(54 + 3 * Math.sin(i / 3) + (i > 16 && i < 37 ? 10 : 0)),
  FreeMB: 49800,
}))
const targets = ['worker.py', 'nginx.exe', 'EventLog', 'report.exe'].map(
  (Name, i) => ({
    ID: 'PROG0' + i,
    Name,
    Version: 'v1',
    Scope: i === 2 ? '后台' : '桌面',
    PID: i === 3 ? 0 : 8024 + i * 12,
    Restarts: i ? 0 : 2,
    Mode: Math.min(i, 2),
    Status: i === 3 ? '已停止' : '运行中',
    Health: i === 0 ? '检测告警' : '',
    Paused: false,
    Writable: i !== 2,
    Available: true,
  }),
)
const Devices = ['工作站 01', '生产服务器', '财务室电脑', '文件服务器'].map(
  (Name, i) => ({
    Name,
    ID: 'NODE0' + i,
    Group: i === 0 ? '开发组' : '办公室',
    Online: i !== 2,
    Last: now - i * 12,
    Metrics: trend[0],
    Trend: trend,
    Targets: i ? targets.slice(1, i + 2) : targets,
  }),
)
const Device = '工作站 01 · NODE00',
  Name = 'worker.py · PROG00'
const snapshot = {
  Now: now,
  Devices,
  Audit: [
    {
      At: now - 350,
      Device,
      Name,
      Action: 'resume',
      State: '已执行',
      Note: '',
    },
  ],
  Alerts: [
    { At: now - 50, Device, Name, Reason: '本机健康检测告警' },
    { At: now - 200, Device, Name, Reason: '自动重启次数增加 2 次' },
  ],
}
async function main() {
  const socket = net.createServer().listen(0, '127.0.0.1')
  await once(socket, 'listening')
  const addr = '127.0.0.1:' + socket.address().port
  await new Promise((resolve) => socket.close(resolve))
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'wcdog-ui-'))
  const server = spawn(exe, ['-listen', addr, '-data', dir], {
    windowsHide: true,
  })
  let browser
  try {
    await once(server.stderr, 'data')
    browser = await chromium.launch({ channel: 'msedge', headless: true })
    const p = await browser.newPage({ viewport: { width: 1320, height: 840 } })
    p.setDefaultTimeout(6000)
    const errors = []
    p.on('pageerror', (e) => errors.push(e.message))
    const click = (name) => p.getByRole('button', { name, exact: true }).click()
    const shot = async (name) => {
      await p.mouse.move(0, 0)
      await p.locator('.toast').waitFor({ state: 'hidden' })
      await p.screenshot({
        path: path.join(output, name + '.png'),
        fullPage: true,
        animations: 'disabled',
      })
    }
    const fits = async () =>
      assert(
        await p.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth,
        ),
        'horizontal overflow',
      )
    await p.goto('http://' + addr)
    await p.getByText('设置管理员密码', { exact: true }).waitFor()
    await p.locator('.art > img').evaluate((image) => image.decode())
    await shot('web-login')
    const password = randomUUID()
    await p.getByLabel('管理员密码').fill(password)
    await p.getByLabel('确认密码').fill(password)
    await click('创建账号并进入中心')
    await p.getByText('连接第一台设备').waitFor()
    await click('绑定设备')
    await click('生成永久绑定码')
    await p.locator('.code-list').waitFor()
    p.once('dialog', (dialog) => dialog.accept())
    await click('撤销')
    await p.locator('.code-list').waitFor({ state: 'hidden' })
    await click('完成')
    await click('退出登录')
    await p.getByLabel('管理员密码').fill(password)
    await click('登录')
    await p.getByText('连接第一台设备').waitFor()
    let command = null,
      offline = false
    await p.route('**/api/dashboard', (r) =>
      offline ? r.abort() : r.fulfill({ json: snapshot }),
    )
    await p.route('**/api/command', (r) => {
      command = r.request().postDataJSON()
      return r.fulfill({ json: true })
    })
    await click('刷新')
    await p.locator('.target').first().waitFor()
    await shot('web')
    const cpu = p.locator('.chart svg g').first()
    assert.equal(await cpu.locator('path').count(), 1)
    // An isolated sample before a data gap needs its own marker. Neither
    // missing readings nor long reporting gaps should get connecting lines.
    Devices[0].Trend = [
      trend[7],
      trend[3],
      trend[2],
      { ...trend[1], CPU: -1 },
      trend[0],
    ]
    await click('刷新')
    await cpu.locator('path').nth(1).waitFor({ state: 'attached' })
    const [line, dots] = await cpu.locator('path').evaluateAll((paths) =>
      paths.map((p) => p.getAttribute('d')),
    )
    assert.equal(line.match(/L/g)?.length, 1)
    assert.equal(dots.match(/M/g)?.length, 2)
    Devices[0].Trend = trend
    await click('刷新')
    await cpu.locator('path').nth(1).waitFor({ state: 'detached' })
    await p.getByLabel('状态筛选').selectOption('离线')
    assert.equal(await p.locator('.pick').count(), 1)
    await p.locator('.target').first().click()
    assert.equal(await p.locator('.controls button').count(), 0)
    await click('设备总览')
    await p.locator('.target').nth(2).click()
    assert.equal(await p.locator('.controls button').count(), 0)
    await p.locator('.pick').first().click()
    assert.equal(await p.locator('.event').count(), 3)
    await shot('web-program')
    await click('暂停守护')
    targets[0].Version = 'v2'
    // Keep the modal open through the regular four-second poll.
    await p.getByText('状态已更新或连接中断', { exact: false }).waitFor()
    assert(await p.getByRole('button', { name: '确认暂停守护' }).isDisabled())
    assert.equal(command, null)
    await click('关闭')
    await click('暂停守护')
    await click('确认暂停守护')
    await p.getByText('已提交', { exact: false }).waitFor()
    assert.deepEqual(
      [command.Action, command.Device, command.Target, command.Version],
      ['pause', 'NODE00', 'PROG00', 'v2'],
    )
    await p.getByLabel('搜索列表').fill('8024')
    assert.equal(await p.locator('.pick').count(), 1)
    await p.getByLabel('搜索列表').fill('')
    offline = true
    await click('刷新')
    await p.getByText('同步中断').waitFor()
    assert(
      await p
        .getByRole('button', { name: '暂停守护', exact: true })
        .isDisabled(),
    )
    offline = false
    await click('刷新')
    await p.getByText('同步中断').waitFor({ state: 'hidden' })
    for (const n of ['操作记录', '异常记录']) {
      await click(n)
      assert(await p.locator('.entry').isVisible())
      await p.getByLabel('搜索列表').fill('不存在')
      await p.getByText('没有匹配的结果').waitFor()
      await click('清除筛选')
    }
    for (const width of [960, 790, 390, 320]) {
      await p.setViewportSize({ width, height: 844 })
      await click('设备总览')
      await fits()
      await p.locator('.pick').first().click()
      await fits()
      if (width === 390) await shot('web-mobile')
      await p.locator('.target').first().click()
      await fits()
      if (width <= 780) await click('返回列表')
      await fits()
    }
    assert.deepEqual(errors, [])
    console.log(
      'PASS setup, login, binding codes, filtering, offline/read-only controls, target identity, event history and mobile navigation',
    )
  } finally {
    if (browser) await browser.close()
    if (server.exitCode === null) {
      server.kill()
      await once(server, 'exit')
    }
    fs.rmSync(dir, { recursive: true, force: true, maxRetries: 3 })
  }
}
main().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
