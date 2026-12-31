<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, watch, nextTick } from 'vue'
import {
  AppWindow,
  HardDrive,
  Monitor,
  LayoutGrid,
  ScrollText,
  LogOut,
  Plus,
  RefreshCw,
  Search,
  ChevronRight,
  ArrowLeft,
  Copy,
  X,
  Link2,
  Unlink,
  FolderPen,
  ShieldCheck,
  Activity,
  Play,
  Pause,
  TriangleAlert,
  Check,
  Clock3,
  KeyRound,
} from 'lucide-vue-next'
import logo from './dog.svg'
import ResourceTrend from './ResourceTrend.vue'
import artwork from './watch.svg'

interface Target {
  ID: string
  Name: string
  Version: string
  Scope: string
  PID: number
  Restarts: number
  Mode: number
  Status: string
  Health: string
  Paused: boolean
  Writable: boolean
  Available: boolean
}
interface Sample {
  At: number
  CPU: number
  Memory: number
  FreeMB: number
}
interface Device {
  ID: string
  Name: string
  Group: string
  Online: boolean
  Last: number
  Metrics: Sample
  Targets: Target[]
  Trend: Sample[]
}
interface Entry {
  At: number
  Device: string
  Name: string
  Action: string
  State: string
  Note: string
}
interface Alert {
  At: number
  Device: string
  Name: string
  Reason: string
}
const nav = ['设备总览', '守护程序', '操作记录', '异常记录']
const icons = [Monitor, LayoutGrid, ScrollText, TriangleAlert]
const otp = ref(''),
  needsOTP = ref(false)
const actions: Record<string, string> = {
  pair: '绑定设备',
  code: '生成永久绑定码',
  'revoke-code': '撤销绑定码',
  group: '更改分组',
  revoke: '解绑设备',
  pause: '暂停守护',
  resume: '恢复守护',
  start: '启动程序',
}
const token = ref(''),
  setup = ref(false),
  local = ref(false),
  ready = ref(false),
  password = ref(''),
  repeat = ref(''),
  error = ref(''),
  notice = ref(''),
  busy = ref(false)
const data = ref<{
  Devices: Device[]
  Audit: Entry[]
  Alerts: Alert[]
  Now: number
}>({ Devices: [], Audit: [], Alerts: [], Now: 0 })
const page = ref(0),
  device = ref(''),
  filter = ref(''),
  query = ref(''),
  modal = ref(''),
  code = ref(''),
  codes = ref<{ ID: string; Prefix: string; Issued: number; Uses: number }[]>(
    [],
  ),
  copied = ref(false)
const address = location.origin
const picked = ref(''),
  stateFilter = ref(''),
  recordKey = ref('')
const online = computed(() => data.value.Devices.filter((d) => d.Online))
const disconnected = ref(false)
const modes = ['强制守护', '异常守护', '仅监控']
const shortID = (value: string) => value.slice(0, 6)
const label = (v: Device | Target) => v.Name + ' · ' + shortID(v.ID)
function isWarning(t: Target) {
  return (
    !t.Available ||
    t.Health === '检测告警' ||
    t.Status === '需检查' ||
    (t.Status === '已停止' && !t.Paused && t.Mode === 0)
  )
}
const warningCount = (d: Device) => d.Targets.filter(isWarning).length
const tone = (d: Device, t: Target) =>
  !d.Online
    ? 'offline'
    : isWarning(t)
      ? 'danger'
      : t.Paused || t.Status !== '运行中'
        ? 'idle'
        : 'on'
const status = (d: Device, t: Target) =>
  !d.Online
    ? '设备离线'
    : !t.Available
      ? '不可用'
      : t.Health === '检测告警'
        ? '检测告警'
        : t.Paused
          ? '已暂停'
          : t.Status
const programs = computed(() =>
  data.value.Devices.flatMap((d) =>
    d.Targets.map((t) => ({ d, t, key: d.ID + '/' + t.ID })),
  ),
)
const groups = computed(() => [
  ...new Set(data.value.Devices.map((d) => d.Group).filter(Boolean)),
])
function match(...text: string[]) {
  return text.join(' ').toLowerCase().includes(query.value.trim().toLowerCase())
}
const devices = computed(() =>
  data.value.Devices.filter(
    (d) =>
      (!filter.value || d.Group === filter.value) &&
      match(d.Name, d.Group, d.ID) &&
      (!stateFilter.value ||
        (stateFilter.value === '在线'
          ? d.Online
          : stateFilter.value === '离线'
            ? !d.Online
            : d.Online && warningCount(d) > 0)),
  ),
)
const current = computed(
  () => devices.value.find((d) => d.ID === device.value) ?? devices.value[0],
)
const rows = computed(() =>
  programs.value.filter(
    ({ d, t }) =>
      (!device.value || d.ID === device.value) &&
      (!filter.value || d.Group === filter.value) &&
      match(d.Name, d.ID, t.Name, t.ID, t.Scope, String(t.PID || '')) &&
      (!stateFilter.value ||
        (stateFilter.value === '需检查'
          ? d.Online && isWarning(t)
          : stateFilter.value === '已暂停'
            ? t.Paused
            : status(d, t) === stateFilter.value)),
  ),
)
const selected = computed(
  () => rows.value.find((r) => r.key === picked.value) ?? rows.value[0],
)
const scopedDevice = computed(() =>
  data.value.Devices.find((d) => d.ID === device.value),
)
const flagOptions = computed(() =>
  page.value === 0
    ? ['在线', '离线', '需检查']
    : ['运行中', '需检查', '已停止', '已暂停', '设备离线'],
)
const time = (n: number) =>
  n ? new Date(n * 1000).toLocaleString('zh-CN', { hour12: false }) : '等待上报'
const clock = (n: number) =>
  n
    ? new Date(n * 1000).toLocaleTimeString('zh-CN', { hour12: false })
    : '同步中'
const disk = (m: Sample) =>
  m.FreeMB < 0
    ? '—'
    : m.FreeMB < 1024
      ? m.FreeMB + ' MB'
      : (m.FreeMB / 1024).toFixed(1) + ' GB'
const records = computed(() => {
  const source = page.value === 2 ? data.value.Audit : data.value.Alerts
  return source
    .map((a) => {
      const action = 'Action' in a ? actions[a.Action] || a.Action : '异常记录'
      const text = 'Reason' in a ? a.Reason : a.State
      const note = 'Note' in a ? a.Note : ''
      return { ...a, action, text, note, key: JSON.stringify(a) }
    })
    .filter((a) => match(a.Device, a.Name, a.action, a.text, a.note))
})
const record = computed(
  () =>
    records.value.find((r) => r.key === recordKey.value) ?? records.value[0],
)
const total = computed(() =>
  page.value === 0
    ? devices.value.length
    : page.value === 1
      ? rows.value.length
      : records.value.length,
)
const recent = computed(() => {
  const row = selected.value
  if (!row) return []
  return [...data.value.Audit, ...data.value.Alerts]
    .filter((a) => a.Device === label(row.d) && a.Name === label(row.t))
    .sort((a, b) => b.At - a.At)
    .slice(0, 5)
})
const form = ref({ Device: '', Target: '', Version: '', Action: '', Group: '' })
const validSelection = computed(() => {
  if (disconnected.value) return false
  const f = form.value
  const d = data.value.Devices.find((d) => d.ID === f.Device)
  if (!d) return false
  if (!f.Target) return true
  const t = d.Targets.find((t) => t.ID === f.Target)
  return !!(d.Online && t?.Available && t.Writable && t.Version === f.Version)
})
const narrowDetail = ref(false)
const inspectorKey = computed(() =>
  [
    page.value,
    page.value === 0
      ? current.value?.ID
      : page.value === 1
        ? selected.value?.key
        : record.value?.key,
  ].join(':'),
)
const dialogClose = ref<HTMLButtonElement>()
let previousFocus: HTMLElement | null = null
watch(modal, async (value) => {
  if (value) {
    previousFocus = document.activeElement as HTMLElement | null
    await nextTick()
    dialogClose.value?.focus({ preventScroll: true })
  } else {
    await nextTick()
    previousFocus?.focus({ preventScroll: true })
  }
})
watch(narrowDetail, async (visible) => {
  if (!window.matchMedia('(max-width: 780px)').matches) return
  await nextTick()
  const target = document.querySelector<HTMLElement>(
    visible ? '.back' : '.pick[aria-pressed=true]',
  )
  target?.focus({ preventScroll: true })
  if (visible) window.scrollTo(0, 0)
  else target?.scrollIntoView({ block: 'nearest' })
})
function choose(key: string) {
  if (page.value === 0) device.value = key
  else if (page.value === 1) picked.value = key
  else recordKey.value = key
  narrowDetail.value = true
}
function openDevice(id: string) {
  go(0)
  choose(id)
}
function openProgram(d: Device, t: Target) {
  go(1, d.ID)
  choose(d.ID + '/' + t.ID)
}
function clearFilter() {
  stateFilter.value = query.value = filter.value = ''
}
const confirmLabel = ref('')
let timer = 0,
  notifyTimer = 0,
  loading = false,
  sequence = 0
function say(msg: string) {
  notice.value = msg
  clearTimeout(notifyTimer)
  notifyTimer = window.setTimeout(() => (notice.value = ''), 3500)
}
function reset() {
  sequence++
  token.value = ''
  data.value = { Devices: [], Audit: [], Alerts: [], Now: 0 }
  go(0)
  close()
  notice.value = ''
  otp.value = ''
}
async function request(op: string, body: object = {}) {
  const response = await fetch('/api/' + op, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-WCDog': token.value },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(12000),
  })
  if (!response.ok) {
    if (response.status === 401) reset()
    throw Error((await response.text()).trim())
  }
  return response.json()
}
async function refresh() {
  if (!token.value || loading) return
  loading = true
  const seq = sequence
  try {
    const d = await request('dashboard')
    if (seq === sequence) {
      data.value = d
      disconnected.value = false
      if (device.value && !d.Devices.some((v: Device) => v.ID === device.value))
        go(0)
      if (!modal.value) error.value = ''
    }
  } catch (e) {
    if (seq !== sequence && token.value) return
    disconnected.value = true
    error.value = token.value
      ? '中心连接失败，当前为上次快照，操作已禁用'
      : String((e as Error).message)
  } finally {
    loading = false
  }
}
async function run(fn: () => Promise<void>) {
  if (busy.value) return
  error.value = ''
  busy.value = true
  try {
    await fn()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
async function init() {
  await run(async () => {
    const info = await request('session')
    setup.value = info.Setup
    local.value = info.Local
    needsOTP.value = info.OTP
    token.value = info.Token
    ready.value = true
    await refresh()
  })
}
onMounted(() => {
  init()
  timer = window.setInterval(refresh, 4000)
})
onUnmounted(() => {
  clearInterval(timer)
  clearTimeout(notifyTimer)
})
function login() {
  run(async () => {
    if (setup.value && password.value !== repeat.value)
      throw Error('两次密码不一致')
    const r = await request(setup.value ? 'setup' : 'login', {
      Password: password.value,
      OTP: otp.value,
    })
    token.value = r.Token
    setup.value = false
    otp.value = password.value = repeat.value = ''
    await refresh()
  })
}
function logout() {
  run(async () => {
    await request('logout')
    reset()
  })
}
function go(p: number, id = '') {
  page.value = p
  device.value = id
  clearFilter()
  picked.value = recordKey.value = ''
  narrowDetail.value = false
}
function close() {
  modal.value = code.value = ''
  codes.value = []
  copied.value = false
  error.value = ''
}
function pair() {
  run(async () => {
    codes.value = await request('codes')
    modal.value = 'pair'
  })
}
function issueCode() {
  run(async () => {
    const r = await request('code')
    if (modal.value !== 'pair') return
    code.value = r.Code
    copied.value = false
    codes.value = await request('codes')
  })
}
function revokeCode(id: string, prefix: string) {
  if (
    !window.confirm(
      '撤销 ' + prefix + '… ？此码将不能再绑定新设备，已绑定的设备仍可连接。',
    )
  )
    return
  run(async () => {
    await request('revoke-code', { Target: id })
    if (code.value.startsWith(prefix)) code.value = ''
    codes.value = await request('codes')
  })
}
async function copy() {
  try {
    await navigator.clipboard.writeText(code.value)
    copied.value = true
  } catch {
    error.value = '请选中绑定码手动复制'
  }
}
function ask(action: string, d: Device, t?: Target) {
  form.value = {
    Device: d.ID,
    Target: t?.ID || '',
    Version: t?.Version || '',
    Action: action,
    Group: d.Group,
  }
  confirmLabel.value =
    d.Name +
    ' · ' +
    d.ID.slice(0, 6) +
    (t ? ' / ' + t.Name + ' · ' + t.Scope + ' · ' + t.ID.slice(0, 6) : '')
  modal.value = action
}
function submit() {
  run(async () => {
    const op = modal.value
    if (op === 'pair') return
    if (!validSelection.value) throw Error('连接或程序状态已改变，请重新确认')
    await request(['group', 'revoke'].includes(op) ? op : 'command', form.value)
    close()
    say(
      op === 'group'
        ? '分组已保存'
        : op === 'revoke'
          ? '设备已解绑'
          : '已提交，可在操作记录中查看结果',
    )
    await refresh()
  })
}
</script>
<template>
  <div v-if="!token" class="gate">
    <main class="signin">
      <div class="art">
        <div class="brand"><img :src="logo" alt="" />WCDog</div>
        <img :src="artwork" alt="" />
        <div>
          <b>统一管理中心</b>
          <p>集中查看设备与程序状态，断网时本机仍独立守护。</p>
        </div>
      </div>
      <form v-if="ready" @submit.prevent="login">
        <KeyRound class="key" />
        <h1>{{ setup ? '设置管理员密码' : '管理员登录' }}</h1>
        <p v-if="setup && !local">首次初始化需要在中心主机本地完成。</p>
        <template v-else>
          <p>
            {{
              setup
                ? '首次使用，请为 admin 设置至少 12 个字符的密码。'
                : '使用本中心的 admin 账号登录。'
            }}
          </p>
          <input type="text" value="admin" autocomplete="username" hidden />
          <label
            >管理员密码<input
              v-model="password"
              required
              minlength="12"
              type="password"
              :autocomplete="setup ? 'new-password' : 'current-password'"
              placeholder="输入密码"
          /></label>
          <label v-if="setup"
            >确认密码<input
              v-model="repeat"
              required
              type="password"
              autocomplete="new-password"
              placeholder="再次输入密码"
          /></label>
          <label v-if="needsOTP"
            >动态验证码<input
              v-model="otp"
              required
              inputmode="numeric"
              autocomplete="one-time-code"
              pattern="[0-9]{6}"
              maxlength="6"
              placeholder="输入身份验证器中的 6 位数字"
          /></label>
          <button class="primary" :disabled="busy">
            {{ setup ? '创建账号并进入中心' : '登录' }}<ChevronRight />
          </button>
        </template>
        <div class="error" v-if="error">{{ error }}</div>
      </form>
      <form v-else @submit.prevent="init">
        <p>{{ error || '正在连接中心…' }}</p>
        <button v-if="error">重试</button>
      </form>
    </main>
  </div>
  <div v-else class="frame">
    <div class="top" :inert="!!modal">
      <div class="rail">
        <div class="brand"><img :src="logo" alt="" />WCDog</div>
        <nav aria-label="管理中心">
          <button
            v-for="(n, i) in nav"
            :key="n"
            :aria-current="i === page ? 'page' : undefined"
            @click="go(i)"
          >
            <component :is="icons[i]" />{{ n }}
          </button>
        </nav>
        <div class="account">
          <span>admin</span
          ><button aria-label="退出登录" title="退出登录" @click="logout">
            <LogOut />
          </button>
        </div>
      </div>
    </div>
    <main class="workspace" :inert="!!modal">
      <header>
        <div class="tools">
          <h1>{{ nav[page] }}</h1>
          <span class="count">{{ total }}</span>
        </div>
        <div class="tools">
          <span class="stamp" :class="{ warn: disconnected }"
            ><Clock3 />{{ disconnected ? '同步中断' : clock(data.Now) }}</span
          >
          <button aria-label="刷新" title="刷新" @click="refresh">
            <RefreshCw />
          </button>
          <button
            class="primary"
            v-if="page < 2"
            @click="pair"
            :disabled="busy || disconnected"
          >
            <Plus />绑定设备
          </button>
        </div>
      </header>
      <div class="error" role="alert" v-if="error && !modal">{{ error }}</div>
      <div class="error" role="alert" v-else-if="disconnected && !modal">
        中心连接中断，显示上次同步的数据。已暂停远程操作。
      </div>
      <section
        class="split"
        :class="{ drill: narrowDetail && total > 0 }"
        v-if="page >= 2 || data.Devices.length"
      >
        <div class="inventory">
          <div class="filters">
            <label class="search"
              ><Search /><input
                v-model="query"
                type="search"
                :placeholder="
                  page === 0
                    ? '搜索设备、分组或编号'
                    : page === 1
                      ? '搜索程序、设备或 PID'
                      : '搜索名称、状态或记录'
                "
                aria-label="搜索列表"
            /></label>
            <div v-if="page < 2" class="tools filters-row">
              <select
                v-if="page === 1 && scopedDevice"
                v-model="device"
                aria-label="选择设备"
              >
                <option value="">全部设备</option>
                <option v-for="d in data.Devices" :key="d.ID" :value="d.ID">
                  {{ d.Name }} · {{ shortID(d.ID) }}
                </option>
              </select>
              <select v-else v-model="filter" aria-label="设备分组">
                <option value="">所有分组</option>
                <option v-for="g in groups" :key="g">{{ g }}</option>
              </select>
              <select v-model="stateFilter" aria-label="状态筛选">
                <option value="">全部状态</option>
                <option v-for="s in flagOptions" :key="s">{{ s }}</option>
              </select>
            </div>
          </div>
          <div class="scroll-list">
            <template v-if="page === 0">
              <button
                v-for="d in devices"
                :key="d.ID"
                class="pick"
                :aria-pressed="current?.ID === d.ID"
                @click="choose(d.ID)"
              >
                <span class="symbol"><Monitor /></span>
                <span class="name"
                  >{{ d.Name
                  }}<small
                    >{{ d.Group || '未分组' }} · {{ shortID(d.ID) }} ·
                    {{ d.Targets.length }} 个程序</small
                  ></span
                >
                <span class="aside"
                  ><span class="state" :class="d.Online ? 'on' : 'offline'">{{
                    d.Online ? '在线' : '离线'
                  }}</span
                  ><small v-if="d.Online && warningCount(d)" class="danger"
                    >{{ warningCount(d) }} 个需检查</small
                  ></span
                >
              </button>
            </template>
            <template v-else-if="page === 1">
              <button
                v-for="{ d, t, key } in rows"
                :key="key"
                class="pick"
                :aria-pressed="selected?.key === key"
                @click="choose(key)"
              >
                <span class="symbol"><AppWindow /></span>
                <span class="name"
                  >{{ t.Name
                  }}<small
                    >{{ d.Name }} · {{ t.Scope }} · {{ shortID(t.ID) }}</small
                  ></span
                >
                <span class="state" :class="tone(d, t)">{{
                  status(d, t)
                }}</span>
              </button>
            </template>
            <template v-else>
              <button
                class="pick"
                v-for="(item, i) in records"
                :key="item.key + i"
                :aria-pressed="record === item"
                @click="choose(item.key)"
              >
                <span class="symbol"
                  ><ScrollText v-if="page === 2" /><TriangleAlert
                    class="warn"
                    v-else
                /></span>
                <span class="name"
                  >{{ page === 2 ? item.action : item.Name
                  }}<small>{{ item.Device }}</small></span
                >
                <span class="aside"
                  ><time>{{ clock(item.At) }}</time
                  ><small v-if="page === 2">{{ item.text }}</small></span
                >
              </button>
            </template>
            <div class="empty" v-if="!total">
              <p v-if="query || filter || stateFilter">没有匹配的结果</p>
              <p v-else-if="page === 1">
                暂无授权程序。请在客户端的「Web 管理」选择程序并保存授权。
              </p>
              <p v-else>暂无{{ nav[page] }}</p>
              <button
                v-if="query || filter || stateFilter"
                @click="clearFilter"
              >
                清除筛选
              </button>
              <button v-if="page === 1 && device" @click="go(1)">
                查看全部设备
              </button>
            </div>
          </div>
          <div class="summary" v-if="page === 0">
            {{ online.length }} 台在线　{{
              data.Devices.length - online.length
            }}
            台离线　{{ programs.length }} 个程序
          </div>
          <div class="summary" v-else-if="page === 1">
            <button class="link" v-if="scopedDevice" @click="go(1)">
              <ArrowLeft />全部设备
            </button>
            <span v-else
              >在线设备中有
              {{ programs.filter(({ d, t }) => d.Online && t.Paused).length }}
              个程序已暂停守护</span
            >
          </div>
          <div class="summary" v-else>显示最近 100 条记录</div>
        </div>
        <div class="inspector" :key="inspectorKey">
          <button class="link back" @click="narrowDetail = false">
            <ArrowLeft />返回列表
          </button>
          <template v-if="page === 0 && current">
            <div class="line top-detail">
              <div>
                <div class="tools">
                  <h2>{{ current.Name }}</h2>
                  <span
                    class="state"
                    :class="current.Online ? 'on' : 'offline'"
                    >{{ current.Online ? '在线' : '离线' }}</span
                  >
                </div>
                <small
                  >{{ current.Group || '未分组' }} ·
                  {{ shortID(current.ID) }}　最后上报
                  {{ time(current.Last) }}</small
                >
              </div>
              <div class="tools">
                <button @click="ask('group', current)" :disabled="disconnected">
                  <FolderPen />分组</button
                ><button
                  class="danger"
                  @click="ask('revoke', current)"
                  :disabled="disconnected"
                >
                  <Unlink />解绑
                </button>
              </div>
            </div>
            <p v-if="!current.Online" class="notice idle">
              <Clock3 />设备离线，以下为最后已知状态。
            </p>
            <div class="section" v-if="current.Last">
              <div class="line">
                <h3>资源趋势</h3>
                <span
                  class="disk"
                  :class="{
                    danger:
                      current.Metrics.FreeMB >= 0 &&
                      current.Metrics.FreeMB < 1024,
                  }"
                  ><HardDrive />最小磁盘剩余 {{ disk(current.Metrics) }}</span
                >
              </div>
              <ResourceTrend
                :samples="current.Trend"
                :latest="current.Metrics"
              />
            </div>
            <div class="section">
              <div class="line">
                <h3>
                  守护程序
                  <span class="count">{{ current.Targets.length }}</span>
                </h3>
                <button
                  v-if="current.Targets.length"
                  class="link"
                  @click="go(1, current.ID)"
                >
                  查看全部<ChevronRight />
                </button>
              </div>
              <button
                class="target"
                v-for="t in current.Targets"
                :key="t.ID"
                @click="openProgram(current, t)"
              >
                <span class="name"
                  >{{ t.Name
                  }}<small>{{ t.Scope }} · {{ shortID(t.ID) }}</small></span
                >
                <span class="strategy">{{
                  !t.Available
                    ? '状态未知'
                    : t.Paused
                      ? '守护已暂停'
                      : modes[t.Mode]
                }}</span>
                <span class="state" :class="tone(current, t)">{{
                  status(current, t)
                }}</span><ChevronRight />
              </button>
              <p v-if="!current.Targets.length">
                暂无已授权程序。请在此设备的「Web 管理」选择程序并保存授权。
              </p>
            </div>
          </template>
          <template v-else-if="page === 1 && selected">
            <div class="line top-detail">
              <div>
                <h2>{{ selected.t.Name }}</h2>
                <button class="link" @click="openDevice(selected.d.ID)">
                  <Monitor />{{ selected.d.Name }} · {{ selected.t.Scope
                  }}<ChevronRight />
                </button>
              </div>
              <span class="state" :class="tone(selected.d, selected.t)">{{
                status(selected.d, selected.t)
              }}</span>
            </div>
            <p class="notice" :class="tone(selected.d, selected.t)">
              <Activity />
              <span
                >{{ selected.d.Online ? '' : '最后已知状态 · '
                }}{{ selected.t.Status
                }}{{ selected.t.Paused ? ' · 已暂停守护' : ''
                }}{{ selected.t.Health ? ' · ' + selected.t.Health : '' }}</span
              >
            </p>
            <dl class="facts">
              <div>
                <dt>守护策略</dt>
                <dd>
                  {{ selected.t.Available ? modes[selected.t.Mode] : '—' }}
                </dd>
              </div>
              <div>
                <dt>进程 PID</dt>
                <dd>{{ selected.t.PID || '—' }}</dd>
              </div>
              <div>
                <dt>自动重启</dt>
                <dd>
                  {{ selected.t.Available ? selected.t.Restarts + ' 次' : '—' }}
                </dd>
              </div>
              <div>
                <dt>实例编号</dt>
                <dd>{{ shortID(selected.t.ID) }}</dd>
              </div>
            </dl>
            <div class="section">
              <div class="line">
                <h3>最近动态</h3>
                <small>最后上报 {{ time(selected.d.Last) }}</small>
              </div>
              <div v-for="(a, i) in recent" :key="i" class="event">
                <time>{{ time(a.At) }}</time>
                <div v-if="'Reason' in a">{{ a.Reason }}</div>
                <div v-else>
                  {{ actions[a.Action] || a.Action }} · {{ a.State
                  }}<small v-if="a.Note">{{ a.Note }}</small>
                </div>
              </div>
              <p v-if="!recent.length">
                中心最近的操作和异常记录中没有此程序的动态。
              </p>
            </div>
            <div class="controls">
              <template
                v-if="
                  selected.t.Writable &&
                  selected.d.Online &&
                  selected.t.Available
                "
              >
                <button
                  v-if="!selected.t.Paused && selected.t.Status === '已停止'"
                  :disabled="busy || disconnected"
                  @click="ask('start', selected.d, selected.t)"
                >
                  <Play />启动程序
                </button>
                <button
                  class="primary"
                  :disabled="busy || disconnected"
                  @click="
                    ask(
                      selected.t.Paused ? 'resume' : 'pause',
                      selected.d,
                      selected.t,
                    )
                  "
                >
                  <Play v-if="selected.t.Paused" /><Pause v-else />{{
                    selected.t.Paused ? '恢复守护' : '暂停守护'
                  }}
                </button>
              </template>
              <span v-else class="stamp"
                ><ShieldCheck />{{
                  !selected.d.Online
                    ? '设备离线，无法操作'
                    : !selected.t.Available
                      ? '状态不可用，请检查本机授权或助手'
                      : '仅查看权限，需在本机授权控制'
                }}</span
              >
            </div>
          </template>
          <template v-else-if="page >= 2 && record">
            <h2>{{ record.action }}</h2>
            <small>{{ time(record.At) }}</small>
            <p
              class="notice"
              :class="
                page === 3
                  ? 'idle'
                  : record.text === '已执行'
                    ? 'on'
                    : 'offline'
              "
            >
              <TriangleAlert v-if="page === 3" /><ScrollText v-else />{{
                record.text
              }}
            </p>
            <dl class="entry">
              <dt>设备</dt>
              <dd>{{ record.Device }}</dd>
              <dt v-if="record.Name">对象</dt>
              <dd v-if="record.Name">{{ record.Name }}</dd>
              <dt v-if="record.note">说明</dt>
              <dd v-if="record.note">{{ record.note }}</dd>
            </dl>
            <p v-if="page === 3">
              时间为管理中心发现变化的时间。请结合本机故障诊断确认原因。
            </p>
          </template>
          <div v-else class="empty">
            <component :is="icons[page]" />
            <p>暂无可显示的详情</p>
          </div>
        </div>
      </section>
      <div v-else class="empty welcome">
        <Link2 />
        <h2>{{ data.Now ? '连接第一台设备' : '正在同步设备' }}</h2>
        <template v-if="data.Now"
          ><p>
            在桌面客户端打开「Web
            管理」，填写服务器地址和绑定码，选择允许管理的程序。
          </p>
          <button
            class="primary"
            :disabled="busy || disconnected"
            @click="pair"
          >
            <Plus />管理绑定码
          </button></template
        >
      </div>
      <footer v-if="local">
        当前仅限本机访问。连接其他电脑时，请为中心配置 HTTPS。
      </footer>
    </main>
    <div class="shade" v-if="modal" @click.self="close" @keydown.esc="close">
      <form
        role="dialog"
        aria-labelledby="dialog-title"
        aria-modal="true"
        @submit.prevent="submit"
      >
        <div class="line">
          <h2 id="dialog-title">
            {{ modal === 'pair' ? '绑定新设备' : actions[modal] }}
          </h2>
          <button
            type="button"
            ref="dialogClose"
            aria-label="关闭"
            @click="close"
          >
            <X />
          </button>
        </div>
        <template v-if="modal === 'pair'"
          ><p>
            打开桌面客户端的「Web
            管理」，填写服务器地址和绑定码。一个码可绑定多台设备，永久有效，直至手动撤销。
          </p>
          <label>服务器地址<input readonly :value="address" /></label>
          <label v-if="code"
            >永久绑定码 · 仅本次显示完整内容，请妥善保存
            <div class="tools">
              <input
                readonly
                :value="code"
                @focus="($event.target as HTMLInputElement).select()"
              /><button type="button" @click="copy">
                <Check v-if="copied" /><Copy v-else />{{
                  copied ? '已复制' : '复制'
                }}
              </button>
            </div></label
          >
          <button
            v-else
            type="button"
            class="primary"
            @click="issueCode"
            :disabled="busy"
          >
            <Plus />生成永久绑定码
          </button>
          <div class="code-list" v-if="codes.length">
            <div class="line" v-for="c in codes" :key="c.ID">
              <div>
                <b>{{ c.Prefix }}…</b> · 已绑定 {{ c.Uses }} 次<small
                  >{{ time(c.Issued) }} 生成</small
                >
              </div>
              <button
                type="button"
                class="danger"
                @click="revokeCode(c.ID, c.Prefix)"
                :disabled="busy"
              >
                撤销
              </button>
            </div>
          </div>
          <p v-if="local" class="warn">
            当前地址仅可绑定本机。其他设备需要可访问的 HTTPS 地址。
          </p>
          <button class="primary" type="button" @click="close">完成</button>
        </template>
        <template v-else
          ><p>{{ confirmLabel }}</p>
          <label v-if="modal === 'group'"
            >设备分组<input
              v-model.trim="form.Group"
              maxlength="30"
              placeholder="留空移出分组"
          /></label>
          <p v-else>
            {{
              modal === 'revoke'
                ? '撤销设备凭证并移除资源趋势。本机程序和守护配置将保留。'
                : modal === 'pause'
                  ? '暂停后程序仍会运行，退出时不会由 WCDog 自动启动。'
                  : modal === 'resume'
                    ? '恢复本机守护策略，已退出的程序可能立即启动。'
                    : '按本机已登记的配置启动该程序。'
            }}
          </p>
          <p class="warn" v-if="!validSelection && !busy">
            状态已更新或连接中断，请关闭后重新确认。
          </p>
          <button class="primary" :disabled="busy || !validSelection">
            确认{{ actions[modal] }}
          </button></template
        >
        <div v-if="error" class="error">{{ error }}</div>
      </form>
    </div>
    <div role="status" class="toast" v-if="notice">{{ notice }}</div>
  </div>
</template>
